package control

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/DogeNet-LLC/omgvela/internal/ipc"
	"github.com/DogeNet-LLC/omgvela/internal/paths"
)

// Client calls the local API of the daemon that owns Paths.
type Client struct{ Paths paths.Paths }

func (c Client) do(ctx context.Context, method, path string, in any, read func(io.Reader) error) error {
	var b []byte
	var e error
	if in != nil {
		b, e = json.Marshal(in)
		if e != nil {
			return e
		}
	}
	conn, e := ipc.Dial(ctx, c.Paths)
	if e != nil {
		return unavailable(ctx)
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	if d, ok := ctx.Deadline(); ok {
		conn.SetDeadline(d)
	}
	req, e := http.NewRequest(method, "http://local/v1/"+path, bytes.NewReader(b))
	if e != nil {
		return e
	}
	req.Close = true
	req.Header["User-Agent"] = nil
	req.Header.Set("Content-Type", "application/json")
	if e = req.Write(conn); e != nil {
		return unavailable(ctx)
	}
	res, e := http.ReadResponse(bufio.NewReader(conn), req)
	if e != nil {
		return unavailable(ctx)
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		return HTTPError(res.StatusCode)
	}
	return read(res.Body)
}

// unavailable keeps the caller's deadline visible: the connection deadline
// fires before ctx.Done, so a timed-out exchange must not read as a missing
// service only.
func unavailable(ctx context.Context) error {
	if d, ok := ctx.Deadline(); ok && !time.Now().Before(d) {
		return fmt.Errorf("%w: %w", ErrUnavailable, context.DeadlineExceeded)
	}
	return ErrUnavailable
}

// call makes one request within 15 seconds and returns the reply body.
func (c Client) call(ctx context.Context, method, path string, in any) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var body []byte
	err := c.do(ctx, method, path, in, func(r io.Reader) error {
		b, e := io.ReadAll(io.LimitReader(r, (16<<20)+1))
		if e == nil && len(b) > 16<<20 {
			e = errors.New("control response too large")
		}
		body = b
		return e
	})
	return body, err
}

func (c Client) send(ctx context.Context, method, path string, in any) error {
	_, err := c.call(ctx, method, path, in)
	return err
}

func get[T any](ctx context.Context, c Client, path string) (v T, err error) {
	b, err := c.call(ctx, "GET", path, nil)
	if err == nil {
		err = json.Unmarshal(b, &v)
	}
	return v, err
}

// Hello identifies the daemon, waiting at most half a second.
func (c Client) Hello(ctx context.Context) (Hello, error) {
	ctx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	return get[Hello](ctx, c, "hello")
}

func (c Client) Status(ctx context.Context) (Status, error) { return get[Status](ctx, c, "status") }

func (c Client) Endpoints(ctx context.Context) ([]Endpoint, error) {
	return get[[]Endpoint](ctx, c, "endpoints")
}

// Requests lists running requests and the most recent finished ones, newest first.
func (c Client) Requests(ctx context.Context) ([]Request, error) {
	return get[[]Request](ctx, c, "requests")
}

func (c Client) Doctor(ctx context.Context) (DoctorReport, error) {
	return get[DoctorReport](ctx, c, "doctor")
}

func (c Client) RestartProgress(ctx context.Context) (Progress, error) {
	return get[Progress](ctx, c, "restart")
}

func (c Client) Apply(ctx context.Context, p Patch) error {
	return c.send(ctx, "PATCH", "settings", p)
}

// SetKey stores key, or clears the stored key when key is empty.
func (c Client) SetKey(ctx context.Context, key string) error {
	if key == "" {
		return c.send(ctx, "DELETE", "key", nil)
	}
	return c.send(ctx, "PUT", "key", map[string]string{"apiKey": key})
}

// Probe schedules a measurement; HTTPError(429) means the cooldown is active.
func (c Client) Probe(ctx context.Context, q Probe) error { return c.send(ctx, "POST", "probe", q) }

// Diagnostics returns the scrubbed support bundle as a zip archive.
func (c Client) Diagnostics(ctx context.Context) ([]byte, error) {
	return c.call(ctx, "POST", "diagnostics", nil)
}

// Restart asks the daemon to exit with ExitUpgrade once it is idle.
func (c Client) Restart(ctx context.Context, r Restart) error {
	return c.send(ctx, "POST", "restart", r)
}

func (c Client) CancelRestart(ctx context.Context) error {
	return c.send(ctx, "DELETE", "restart", nil)
}

// Shutdown asks the daemon to exit, letting requests finish for up to grace.
func (c Client) Shutdown(ctx context.Context, grace time.Duration) error {
	return c.send(ctx, "POST", "shutdown", map[string]int{"graceSeconds": int(grace / time.Second)})
}

// Await asks Hello every 150 ms until the daemon answers or d passes.
func (c Client) Await(ctx context.Context, d time.Duration) (Hello, error) {
	ctx, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	for {
		h, err := c.Hello(ctx)
		if err == nil {
			return h, nil
		}
		select {
		case <-ctx.Done():
			return Hello{}, err
		case <-time.After(150 * time.Millisecond):
		}
	}
}

// AwaitGone asks Hello every 150 ms until the daemon stops answering or d passes.
func (c Client) AwaitGone(ctx context.Context, d time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	for {
		if _, err := c.Hello(ctx); err != nil && ctx.Err() == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
}

// Events streams events after since to f until ctx ends or the stream breaks.
func (c Client) Events(ctx context.Context, since uint64, f func(Event)) error {
	return c.events(ctx, "events?since="+strconv.FormatUint(since, 10), f)
}

// OperationalEvents streams non-request events after since, avoiding per-request
// SSE traffic for UIs that already poll /v1/requests.
func (c Client) OperationalEvents(ctx context.Context, since uint64, f func(Event)) error {
	return c.events(ctx, "events?exclude=request&since="+strconv.FormatUint(since, 10), f)
}

func (c Client) events(ctx context.Context, path string, f func(Event)) error {
	return c.do(ctx, "GET", path, nil, func(r io.Reader) error {
		scanner := bufio.NewScanner(r)
		for scanner.Scan() {
			if line, ok := strings.CutPrefix(scanner.Text(), "data: "); ok {
				var v Event
				if e := json.Unmarshal([]byte(line), &v); e != nil {
					return e
				}
				f(v)
			}
		}
		return scanner.Err()
	})
}
