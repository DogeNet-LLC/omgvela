//go:build !windows

package app

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/DogeNet-LLC/omgvela/internal/control"
	"github.com/DogeNet-LLC/omgvela/internal/i18n"
	"github.com/DogeNet-LLC/omgvela/internal/paths"
)

// Run the installed command interface over a real local socket. Keep the
// runtime directory short and independent of other test processes.
func TestForegroundLifecycle(t *testing.T) {
	if testing.Short() {
		t.Skip("builds executable")
	}
	d, err := os.MkdirTemp("/tmp", "vela")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(d)
	bin := filepath.Join(d, "omgvela")
	if out, err := exec.Command("go", "build", "-o", bin, "../../cmd/omgvela").CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	home := filepath.Join(d, "long-temporary-directory-name")
	env := []string{"HOME=" + d, "OMGVELA_HOME=" + home, "OMGVELA_CONFIG_URLS=https://config.example.test", "TMPDIR=" + d}
	command := func(args ...string) *exec.Cmd { c := exec.CommandContext(ctx, bin, args...); c.Env = env; return c }
	const key = "sk-test-0000"
	run := func(want int, args ...string) string {
		c := command(args...)
		c.Stdin = strings.NewReader(key + "\n")
		b, err := c.CombinedOutput()
		if bytes.Contains(b, []byte(key)) {
			t.Fatal("unmasked output")
		}
		if c.ProcessState == nil || c.ProcessState.ExitCode() != want {
			t.Fatal(args, err, string(b))
		}
		return string(b)
	}
	port := func() string {
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		return strconv.Itoa(l.Addr().(*net.TCPAddr).Port)
	}
	run(0, "selftest")
	run(0, "config", "set", "listen.port", port())
	child := command("run", "--no-tui", "--log-format", "json")
	var log bytes.Buffer
	child.Stderr = &log
	if err = child.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if child.ProcessState == nil {
			child.Process.Kill()
			child.Wait()
		}
	}()
	client := control.Client{Paths: paths.Paths{Data: home, Run: filepath.Join(home, "run")}}
	for range 100 {
		if _, err = client.Hello(ctx); err == nil {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	run(0)
	run(5, "run")
	// Run flags are not environment overrides, so doctor names only the environment.
	out, _ := command("doctor", "--json").Output()
	var report control.DoctorReport
	if err = json.Unmarshal(out, &report); err != nil {
		t.Fatal(err, string(out))
	}
	for _, c := range report.Checks {
		if c.ID == "settings" && c.Params["names"] != "OMGVELA_CONFIG_URLS" {
			t.Fatal("settings check:", c.Code, c.Params)
		}
	}
	p := port()
	run(0, "config", "set", "listen.port", p)
	if !strings.Contains(run(0, "status", "--json"), ":"+p+"/v1") {
		t.Fatal("live rebind")
	}
	run(0, "key", "set", "--stdin")
	if !strings.Contains(run(0, "key", "status"), "file") {
		t.Fatal("key not stored")
	}
	run(0, "probe")
	name := filepath.Join(d, "bundle.zip")
	run(0, "diagnostics", "-o", name)
	z, err := zip.OpenReader(name)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	for _, f := range z.File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(r)
		r.Close()
		if err != nil || bytes.Contains(b, []byte(home)) || bytes.Contains(b, []byte(key)) {
			t.Fatal("unsafe bundle", f.Name)
		}
		if f.Name == "env.txt" && bytes.Contains(b, []byte("OMGVELA_LOG_FORMAT")) {
			t.Fatal("bundle lists a run flag as an environment override")
		}
	}
	run(0, "key", "clear")
	if !strings.Contains(run(0, "key", "status"), "unset") {
		t.Fatal("key not cleared")
	}
	if err = client.Shutdown(ctx, time.Second); err != nil {
		t.Fatal(err)
	}
	if err = child.Wait(); err != nil || strings.Contains(log.String(), key) {
		t.Fatal("shutdown or redaction failed", err)
	}
	// The --listen flag beats OMGVELA_LISTEN and outlives settings changes.
	override := port()
	env = append(env, "OMGVELA_LISTEN=127.0.0.1:"+port(), "OMGVELA_ENDPOINTS=https://extra.example.test", "OMGVELA_UPSTREAM_PROXY=http://proxy.example.test", "OMGVELA_API_KEY="+key)
	child = command("daemon", "--service", "--listen", "127.0.0.1:"+override)
	if err = child.Start(); err != nil {
		t.Fatal(err)
	}
	for range 100 {
		if hello, e := client.Hello(ctx); e == nil && hello.Mode == "service" {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	run(0, "config", "set", "language", "zh-Hans")
	data, e := os.ReadFile(filepath.Join(home, "settings.json"))
	if e != nil || !bytes.Contains(data, []byte("zh_CN")) || bytes.Contains(data, []byte("example.test")) || bytes.Contains(data, []byte("configUrls")) || !bytes.Contains(data, []byte(p)) {
		t.Fatal("override persisted", e)
	}
	if !strings.Contains(run(0, "status", "--json"), ":"+override+"/v1") {
		t.Fatal("runtime override dropped")
	}
	// A refused change reads the same whether the daemon or the CLI applies it.
	refusals := func() [2]string {
		return [2]string{run(1, "key", "clear"), run(1, "config", "set", "log.level", "loud")}
	}
	online := refusals()
	if err = client.Restart(ctx, control.Restart{Wait: 2, Timeout: "cancel"}); err != nil {
		t.Fatal(err)
	}
	if err = child.Wait(); err == nil || child.ProcessState.ExitCode() != 75 {
		t.Fatal("restart exit", err)
	}
	zh := i18n.For(i18n.ZhCN).Err
	if offline := refusals(); online != offline || online != [2]string{zh.KeyFromEnv + "\n", zh.Refused + "\n"} {
		t.Fatalf("online %q, offline %q", online, offline)
	}
	run(0, "service", "uninstall", "--purge")
	if _, e := os.Stat(filepath.Join(home, "secrets.json")); !os.IsNotExist(e) {
		t.Fatal("offline purge failed", e)
	}
}

func TestLiveRotation(t *testing.T) {
	name := filepath.Join(t.TempDir(), "omgvela.log")
	l, e := openLog(name)
	if e != nil {
		t.Fatal(e)
	}
	defer l.Close()
	logs := tail{out: l}
	for i := 0; i < 7; i++ {
		if _, e = logs.Write(bytes.Repeat([]byte{byte(i)}, logLimit)); e != nil {
			t.Fatal(e)
		}
	}
	for i := 0; i <= 5; i++ {
		path := name
		if i > 0 {
			path += "." + strconv.Itoa(i)
		}
		f, e := os.Open(path)
		if e != nil {
			t.Fatal(e)
		}
		var b [1]byte
		_, e = f.Read(b[:])
		fi, err := f.Stat()
		f.Close()
		if e != nil || err != nil || fi.Mode().Perm() != 0600 || int(b[0]) != 6-i {
			t.Fatal("rotation", i)
		}
	}
	if _, e = os.Stat(name + ".6"); !os.IsNotExist(e) {
		t.Fatal("unbounded rotation")
	}
}
