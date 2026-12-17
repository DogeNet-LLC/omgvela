package control

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const retained = 2000 // events a reader can catch up on

// events keeps the latest events and wakes the readers waiting for more.
type events struct {
	mu     sync.Mutex
	ring   [retained]Event
	seq    uint64
	signal chan struct{} // closed and replaced by each publish
}

func (b *events) publish(e Event) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.seq++
	e.Seq, e.Time = b.seq, time.Now()
	b.ring[(b.seq-1)%retained] = e
	if b.signal != nil {
		close(b.signal)
		b.signal = nil
	}
}

// after returns the retained events after seq, the seq they end at, and a
// channel the next publish closes. A seq ahead of the log starts over.
func (b *events) after(seq uint64) ([]Event, uint64, <-chan struct{}) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.signal == nil {
		b.signal = make(chan struct{})
	}
	if seq > b.seq {
		seq = 0
	}
	seq = max(seq, b.seq-min(b.seq, retained))
	var batch []Event
	for ; seq < b.seq; seq++ {
		batch = append(batch, b.ring[seq%retained])
	}
	return batch, seq, b.signal
}

// stream serves the events after ?since= as server-sent events until the client leaves.
func (b *events) stream(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	since, _ := strconv.ParseUint(q.Get("since"), 10, 64)
	excludeReq := q.Get("exclude") == "request"
	w.Header().Set("Content-Type", "text/event-stream")
	ctrl := http.NewResponseController(w)
	ctrl.Flush()
	for {
		batch, next, wake := b.after(since)
		since = next
		wrote := false
		for _, v := range batch {
			if excludeReq && strings.HasPrefix(v.Kind, "request.") {
				continue
			}
			data, _ := json.Marshal(v)
			if _, err := fmt.Fprintf(w, "id: %d\ndata: %s\n\n", v.Seq, data); err != nil {
				return
			}
			wrote = true
		}
		if wrote && ctrl.Flush() != nil {
			return
		}
		select {
		case <-wake:
		case <-r.Context().Done():
			return
		case <-time.After(15 * time.Second):
			if _, err := io.WriteString(w, ": keepalive\n\n"); err != nil || ctrl.Flush() != nil {
				return
			}
		}
	}
}
