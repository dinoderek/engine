package controlcmd

import (
	"bytes"
	"context"
	"database/sql"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/recovery"
	"github.com/dinoderek/engine/internal/remote"
)

func TestServeDefaultsToTheDocumentedPaths(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	e, _ := environment(t)
	tokenPath := filepath.Join(hosts.ConfigDir(e.Home), ServerTokenFile)
	if code := Main([]string{"serve", "--foreground"}, e); code != 1 || !strings.Contains(e.Err.(*bytes.Buffer).String(), tokenPath) {
		t.Fatalf("missing default credential: %d %s", code, e.Err)
	}
	if err := os.MkdirAll(filepath.Dir(tokenPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tokenPath, []byte(control.Secret()+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(t.TempDir(), "backup.db")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	cancelled := e
	cancelled.Context = ctx
	if code := Main([]string{"serve", "--backup", backup}, cancelled); code != 1 || !strings.Contains(e.Err.(*bytes.Buffer).String(), "context canceled") {
		t.Fatalf("cancelled backup: %d %s", code, e.Err)
	}
	if code := Main([]string{"serve", "--backup", backup}, e); code != 0 {
		t.Fatalf("serve with defaults: %d %s", code, e.Err)
	}
	copied, err := control.Open(backup)
	if err != nil {
		t.Fatal(err)
	}
	if err = copied.Read(context.Background(), func(*control.Tx) error { return nil }); err != nil {
		t.Fatal(err)
	}
	_ = copied.Close()
	for _, path := range []string{filepath.Join(e.Home, ServerDBPath), backup} {
		if _, err := os.Stat(path); err != nil {
			t.Fatal(err)
		}
	}
}

// A server started after a crash clears what the crash left in the
// observation cache, with nothing submitted.
func TestServeSweepsTheObservationCache(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	e := Env{Context: ctx, Out: io.Discard, Err: io.Discard, Home: t.TempDir(), Getenv: func(string) string { return "" }}
	dir, token := t.TempDir(), filepath.Join(t.TempDir(), "token")
	staged := filepath.Join(dir, control.ObservationDirName, ".staged-"+strings.Repeat("a", 32))
	if err := os.Mkdir(filepath.Dir(staged), 0o700); err != nil {
		t.Fatal(err)
	}
	for path, text := range map[string]string{staged: "half", token: control.Secret()} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	done := make(chan int, 1)
	go func() {
		done <- serveMain([]string{"--foreground", "--token-file", token, "--db", filepath.Join(dir, "db"), "--listen", "127.0.0.1:0"}, e)
	}()
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Lstat(staged); os.IsNotExist(err) {
			break
		}
		if time.Now().After(deadline) {
			t.Error("the staged file is still there")
			break
		}
	}
	cancel()
	if code := <-done; code != 0 {
		t.Errorf("exit %d", code)
	}
}

// A server packs, in the background, a run that an older one stored as rows.
func TestServePacksStoredGateRuns(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	e := Env{Context: ctx, Out: io.Discard, Err: io.Discard, Home: t.TempDir(), Getenv: func(string) string { return "" }}
	path, token := filepath.Join(t.TempDir(), "db"), filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(token, []byte(control.Secret()), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := control.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = store.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err = db.Exec(`INSERT INTO gate_runs(repo,run,started,attempt,data) VALUES('r1','old','2026-11-07T08:00:00Z','','{"sealed":"2026-11-07T09:00:00Z"}');
 INSERT INTO gate_rows(repo,run,kind,scope,data) VALUES('r1','old','package','','{"kind":"package","lane":"unit","name":"a","seconds":1,"result":"pass"}')`); err != nil {
		t.Fatal(err)
	}
	done := make(chan int, 1)
	go func() {
		done <- serveMain([]string{"--foreground", "--token-file", token, "--db", path, "--listen", "127.0.0.1:0"}, e)
	}()
	rows, blocks := 1, 0
	for deadline := time.Now().Add(30 * time.Second); rows != 0 || blocks != 1; time.Sleep(10 * time.Millisecond) {
		if err = db.QueryRow("SELECT (SELECT count(*) FROM gate_rows),(SELECT count(*) FROM gate_blocks)").Scan(&rows, &blocks); err != nil {
			t.Error(err)
			break
		}
		if time.Now().After(deadline) {
			t.Errorf("%d rows and %d blocks", rows, blocks)
			break
		}
	}
	cancel()
	if code := <-done; code != 0 {
		t.Errorf("exit %d", code)
	}
}

func TestBackgroundRunsEveryLoopUntilShutdown(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var started, stopped atomic.Int32
	loop := func(ctx context.Context) {
		started.Add(1)
		<-ctx.Done()
		stopped.Add(1)
	}
	done := make(chan struct{})
	go func() { background(loop, loop)(ctx); close(done) }()
	cancel()
	<-done
	if started.Load() != 2 || stopped.Load() != 2 {
		t.Fatalf("started %d, stopped %d", started.Load(), stopped.Load())
	}
}

func TestObserverReachesHostsThroughTheHostConfig(t *testing.T) {
	e, svc := environment(t)
	dir := hosts.ConfigDir(e.Home)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "host"), []byte("devbox\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	clients := hostClients(context.Background(), e, time.Minute)
	if _, ok := clients(hosts.Host{Name: "devbox"}).(remote.Local); !ok {
		t.Fatal("this host is not reached in-process")
	}
	if c, ok := clients(hosts.Host{Name: "mac", Address: "mac.example.test"}).(remote.SSH); !ok || c.Address != "mac.example.test" {
		t.Fatal("another host is not reached over SSH")
	}
	service, c, obs, _ := wire(svc.Store, "http://control.test", e)
	if c.Observer != obs || c.Service.Observe == nil || service.Observe == nil || service.Reconcile == nil {
		t.Fatal("the session view is not wired to the observer")
	}
	if c.Board == nil || service.Hosts == nil || c.Service.Hosts == nil {
		t.Fatal("the host-status op is not wired to the coordinator's board")
	}
	if service.RecoveryPolicy == nil || c.Service.RecoveryPolicy == nil || service.RecoveryPolicy().Revision != c.RecoveryStatus().Revision || service.RecoveryPolicy().Read {
		t.Fatal("the recovery-status op is not wired to the policy the coordinator holds")
	}
	if c.Ready == nil || c.Ready.Client == nil {
		t.Fatal("the coordinator does not probe readiness")
	}
	if c.DiagnosisClient == nil {
		t.Fatal("no diagnosis client: diagnoses would share the coordinator's shorter host-call limit")
	}
	if len(c.Recovery) != 7 || c.Recovery[0].Class() != recovery.Merge || c.Recovery[1].Class() != recovery.Dispatch || c.Recovery[2].Class() != recovery.Host ||
		c.Recovery[3].Class() != recovery.Limit || c.Recovery[4].Class() != recovery.Session || c.Recovery[5].Class() != recovery.Cleanup ||
		c.Recovery[6].Class() != recovery.Death {
		t.Fatalf("recovery classes %v: the merge, dispatch, host, limit, session, cleanup and death classes are not registered", c.Recovery)
	}
	if _, err := obs.Config(); err == nil {
		t.Fatal("a missing hosts.toml was accepted")
	}
	if got := obs.Observation("a1"); got.State != "unknown" {
		t.Fatalf("unobserved attempt: %+v", got)
	}
}
