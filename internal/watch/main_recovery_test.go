package watch

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/recovery"
	"github.com/dinoderek/engine/internal/serverops"
)

// server is a fake control server: down or up, holding a recovery policy
// revision, recording outage reports.
type server struct {
	mu       sync.Mutex
	down     bool
	revision string
	// failing is a [recovery] table in error on the server.
	failing string
	// notify is the operator's notifications setting.
	notify string
	reqs   []control.Request
}

func (s *server) Call(_ context.Context, r control.Request) (control.Response, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reqs = append(s.reqs, r)
	if s.down {
		return control.Response{}, errors.New("context deadline exceeded")
	}
	if r.Op == "recovery-status" {
		return control.Response{Recovery: &control.RecoveryStatus{Policy: &control.RecoveryPolicyStatus{Read: true, Revision: s.revision, Error: s.failing}}}, nil
	}
	if r.Op == control.OpReportSettings {
		return control.Response{ReportSettings: &control.ReportSettings{Notifications: s.notify}}, nil
	}
	return control.Response{}, nil
}

func (s *server) ops(op string) []control.Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []control.Request
	for _, r := range s.reqs {
		if r.Op == op {
			out = append(out, r)
		}
	}
	return out
}

// unitService is a fake server unit that failed, and runs once started.
type unitService struct {
	srv    *server
	starts int
}

func (u *unitService) Read() (serverops.Unit, error) {
	if u.starts > 0 {
		return serverops.Unit{Host: "devbox", Name: "engine-server.service", Active: "active", Result: "success"}, nil
	}
	return serverops.Unit{Host: "devbox", Name: "engine-server.service", Active: "failed", Result: "exit-code"}, nil
}

func (u *unitService) Start() error {
	u.starts++
	u.srv.mu.Lock()
	u.srv.down = false
	u.srv.mu.Unlock()
	return nil
}

// The watcher's boundary as engine watch builds it: the policy from this
// host's hosts.toml, its revision from the server while it answers, the
// diagnosis with this host's default harness, and the report under a key of
// the outage.
func TestWatchRecoversAFailedServerThroughItsBoundary(t *testing.T) {
	h := home(t, 0o600)
	dir := filepath.Join(h, ".config", "engine")
	toml := hostsTOML + "\n[recovery]\nmode = \"auto\"\n"
	for file, content := range map[string]string{"hosts.toml": toml, "host": "mac\n"} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := hosts.Load(filepath.Join(dir, "hosts.toml"))
	if err != nil {
		t.Fatal(err)
	}
	srv := &server{revision: cfg.Recovery.Revision, notify: control.NotifyAll}
	unit := &unitService{srv: srv}
	bot, sent := bot(t)
	var errOut strings.Builder
	e := env(h, nil, bot.URL, 6, &errOut)
	e.Connect = func() (Caller, error) { return srv, nil }
	now := start
	e.Now = func() time.Time { return now }
	e.Service = unit
	var harness string
	e.Diagnose = func(r hostops.DiagnoseRequest) (hostops.Diagnosis, error) {
		harness = r.Harness
		return hostops.Diagnosis{Answer: answer(recovery.StartService, 5)}, nil
	}
	n := 0
	e.Wait = func(context.Context, time.Duration) bool {
		n++
		now = now.Add(Interval)
		if n == 1 {
			srv.mu.Lock()
			srv.down = true
			srv.mu.Unlock()
		}
		return n < 5
	}
	if code := Main([]string{"--chat", "42"}, e); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	if unit.starts != 1 || harness != "claude" || len(*sent) != 3 {
		t.Fatalf("starts %d, harness %q, sent %v, stderr %s", unit.starts, harness, *sent, errOut.String())
	}
	reports := srv.ops("outage-report")
	want := "outage/" + outageID("devbox", start.Add(Interval))
	if len(reports) != 1 || reports[0].Key != want || reports[0].Outage == nil || len(reports[0].Outage.Actions) != 1 {
		t.Errorf("reports %+v, want key %s", reports, want)
	}
}

// Without the service or the diagnosis, the watcher only alerts; with them,
// a host whose harnesses exclude the default diagnoses with its first, and
// a host file that does not read leaves none.
func TestWatchRecoveryWiring(t *testing.T) {
	h := home(t, 0o600)
	cfg, err := hosts.Load(filepath.Join(h, ".config", "engine", "hosts.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if recoveryFor(Env{Home: h}, &caller{}, cfg) != nil {
		t.Error("recovery without its boundary")
	}
	dir := filepath.Join(h, ".config", "engine")
	if got := diagnostician(dir, cfg); got != "" {
		t.Errorf("no host file: %q", got)
	}
	if err := os.WriteFile(filepath.Join(dir, "host"), []byte("mac\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := diagnostician(dir, cfg); got != "claude" {
		t.Errorf("default: %q", got)
	}
	cfg.DefaultHarness = "codex"
	if got := diagnostician(dir, cfg); got != "claude" {
		t.Errorf("first: %q", got)
	}
	rec := recoveryFor(Env{Home: h, Service: &unitService{srv: &server{}}, Diagnose: func(hostops.DiagnoseRequest) (hostops.Diagnosis, error) {
		return hostops.Diagnosis{}, nil
	}}, &server{revision: "r"}, cfg)
	if pol, err := rec.Policy(); err != nil || pol.Class(recovery.Server).Mode != recovery.Auto {
		t.Errorf("policy %+v, %v", pol, err)
	}
	if rev, err := rec.Revision(context.Background()); err != nil || rev != "r" {
		t.Errorf("revision %q, %v", rev, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "hosts.toml"), []byte(hostsTOML+"\n[recovery]\nmode = \"sometimes\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := rec.Policy(); err == nil {
		t.Error("an invalid [recovery] table loaded")
	}
	if err := os.WriteFile(filepath.Join(dir, "hosts.toml"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := rec.Policy(); err == nil {
		t.Error("a broken hosts.toml loaded")
	}
	// A server whose policy is in error reports no revision.
	bad := &server{revision: "r", failing: "line 3: unknown mode"}
	if rev, _ := recoveryFor(Env{Home: h, Service: &unitService{srv: bad}, Diagnose: func(hostops.DiagnoseRequest) (hostops.Diagnosis, error) {
		return hostops.Diagnosis{}, nil
	}}, bad, cfg).Revision(context.Background()); rev != "" {
		t.Errorf("revision %q", rev)
	}
}
