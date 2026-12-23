package codex

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// proxyThreadsVar makes the test binary stand in for `codex app-server
// proxy`: a WebSocket server on stdio whose value is its loaded threads.
const proxyThreadsVar = "ENGINE_TEST_PROXY_THREADS"

func TestMain(m *testing.M) {
	if threads, ok := os.LookupEnv(proxyThreadsVar); ok {
		serveThreads(threads)
		return
	}
	os.Exit(m.Run())
}

func serveThreads(threads string) {
	l := &pipeListener{conns: make(chan net.Conn, 1), done: make(chan struct{})}
	l.conns <- &streamConn{r: os.Stdin, w: os.Stdout}
	srv := &http.Server{ReadHeaderTimeout: time.Minute, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() { _ = l.Close() }()
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		ctx := context.Background()
		// Each message must arrive whole and in order, or no reply is sent.
		for _, want := range []string{`"method":"initialize"`, `"method":"initialized"`, loadedRequest} {
			_, msg, err := c.Read(ctx)
			if err != nil || !strings.Contains(string(msg), want) {
				return
			}
			if want == `"method":"initialize"` {
				_ = c.Write(ctx, websocket.MessageText, []byte(`{"id":1,"result":{}}`))
			}
		}
		_ = c.Write(ctx, websocket.MessageText, []byte(`{"method":"remoteControl/status/changed","params":{}}`))
		_ = c.Write(ctx, websocket.MessageText, fmt.Appendf(nil, `{"id":2,"result":{"data":[%s],"nextCursor":null}}`, threads))
		_, _, _ = c.Read(ctx) // until the client closes its end
	})}
	_ = srv.Serve(l)
}

func TestLoadedThreadsAreReadThroughARealShell(t *testing.T) {
	t.Parallel()
	needTools(t, "sh", "grep", "mktemp", "sleep")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	many := strings.TrimSuffix(strings.Repeat(`"01a2a235-bcf9-7712-9263-a53c44f264a9",`, 200), ",")
	for name, tt := range map[string]struct {
		proxy string
		n     int
		known bool
		tries int
	}{
		"idle":     {proxyThreadsVar + "= " + self, 0, true, loadedTries},
		"in use":   {proxyThreadsVar + `='"01a2"' ` + self, 1, true, loadedTries},
		"many":     {proxyThreadsVar + "='" + many + "' " + self, 200, true, loadedTries},
		"no proxy": {filepath.Join(t.TempDir(), "absent"), 0, false, 2},
		"hung":     {"sleep 600", 0, false, 2},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			out, err := exec.CommandContext(ctx, "sh", "-c", loadedThreadsCommand(tt.proxy, tt.tries)).Output()
			if err != nil {
				t.Fatal(err)
			}
			if n, known := loadedThreads(string(out)); n != tt.n || known != tt.known {
				t.Fatalf("%d threads, known %v, from %q", n, known, out)
			}
		})
	}
}

// A process whose parent is the updater is not setup's, whatever its own
// arguments say.
func TestUpdaterChildReadsTheParentProcess(t *testing.T) {
	t.Parallel()
	needTools(t, "sh", "ps", "awk", "bash", "sleep")
	dir := t.TempDir()
	child := func(parent string) string {
		file := filepath.Join(dir, strings.ReplaceAll(parent, " ", "-"))
		// The parent stays bash, renamed, and starts the daemon as its child.
		script := `sleep 60 & echo $! > "$1.tmp" && mv "$1.tmp" "$1"; wait`
		cmd := exec.Command("bash", "-c", `exec -a "$0" bash -c "$1" "$0" "$2"`, "/x/codex "+parent, script, file)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
		for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			if pid, err := os.ReadFile(file); err == nil {
				t.Cleanup(func() { _ = exec.Command("kill", strings.TrimSpace(string(pid))).Run() })
				return strings.TrimSpace(string(pid))
			}
			if time.Now().After(deadline) {
				t.Fatal("the child did not start")
			}
		}
	}
	for pid, want := range map[string]string{
		child("app-server daemon pid-update-loop"): "updater",
		child("remote-control start"):              "own",
		"0":                                        "",
	} {
		out, err := exec.Command("sh", "-c", updaterChildCommand(pid)).Output()
		if got := strings.TrimSpace(string(out)); err != nil || got != want {
			t.Errorf("process %s: %q, %v, want %q", pid, got, err, want)
		}
	}
}

func needTools(t *testing.T, tools ...string) {
	t.Helper()
	for _, tool := range tools {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " is not installed")
		}
	}
}
