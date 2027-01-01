package controlcmd

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/controlrun"
	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/harness/registry"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/remote"
	"github.com/dinoderek/engine/internal/session"
	"github.com/dinoderek/engine/internal/telegram"
)

// ServerDBPath is the control server's default database, under home.
const ServerDBPath = ".local/share/engine/server/control.db"

// ServerTokenFile is the operator credential that the server and the CLI read
// by default, in engine's config directory.
const ServerTokenFile = "server-token"

func serveMain(args []string, e Env) int {
	fs := flag.NewFlagSet("engine serve", flag.ContinueOnError)
	fs.SetOutput(e.Err)
	db := fs.String("db", filepath.Join(e.Home, ServerDBPath), "database path")
	tokenPath := fs.String("token-file", filepath.Join(hosts.ConfigDir(e.Home), ServerTokenFile), "private operator credential")
	listen := fs.String("listen", "127.0.0.1:7331", "private listen address")
	advertise := fs.String("advertise", "", "origin reachable from execution hosts")
	backup := fs.String("backup", "", "write a consistent backup and exit")
	var hold upgradeHold
	fs.StringVar(&hold.run, "upgrade-hold", "", "hold --hosts for this upgrade run while the server is stopped, and exit")
	fs.StringVar(&hold.commit, "commit", "", "the commit the upgrade brings the held hosts to")
	fs.StringVar(&hold.hosts, "hosts", "", "the hosts the upgrade holds, comma-separated")
	foreground := fs.Bool("foreground", false, "run the server in this process instead of starting it on its host")
	onHost := fs.String("on-host", "", "start the server here, on the named host (engine serve's own hop)")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return 2
	}
	offline := *backup != "" || hold.run != ""
	if *backup != "" && hold.run != "" {
		fmt.Fprintln(e.Err, "engine serve: --backup and --upgrade-hold are separate runs")
		return 2
	}
	if !*foreground && !offline {
		var set []string
		fs.Visit(func(f *flag.Flag) {
			if f.Name != "on-host" {
				set = append(set, "--"+f.Name)
			}
		})
		if len(set) > 0 {
			fmt.Fprintf(e.Err, "engine serve: %s needs --foreground; without it, engine serve starts the server on the host config.toml names\n", strings.Join(set, ", "))
			return 2
		}
		return launchServer(e, *onHost)
	}
	if offline {
		return serveOffline(*db, *tokenPath, *backup, hold, e)
	}
	token, err := control.ReadCredential(*tokenPath)
	if err != nil {
		fmt.Fprintf(e.Err, "engine serve: operator credential %s: %v\n", *tokenPath, err)
		return 1
	}
	if err = checkAPIKeyDeclarations(e); err != nil {
		fmt.Fprintln(e.Err, "engine serve:", err)
		return 1
	}
	store, err := control.Open(*db)
	if err != nil {
		fmt.Fprintln(e.Err, "engine serve:", err)
		return 1
	}
	defer closeStore(store, e)
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		fmt.Fprintln(e.Err, "engine serve:", err)
		return 1
	}
	if *advertise == "" {
		*advertise = "http://" + ln.Addr().String()
	}
	if _, err = control.Endpoint(*advertise); err != nil {
		_ = ln.Close()
		fmt.Fprintln(e.Err, "engine serve:", err)
		return 1
	}
	ctx, stop := serveContext(e.Context)
	defer stop()
	e.Context = ctx
	logf := func(format string, args ...any) { fmt.Fprintf(e.Err, format+"\n", args...) }
	service, c, obs, sessions := wire(store, *advertise, e)
	fmt.Fprintf(e.Out, "engine server listening on %s\n", ln.Addr())
	if err = Serve(ctx, ln, control.Handler(service, token, logf), background(c.Run, sessions.Run, c.RunReviewAudits, obs.Run, service.RunObservationSweep, service.RunGatePacking, service.RunKnowledgeIndex, telegram.Configured(e.Home, service, logf))); err != nil {
		fmt.Fprintln(e.Err, "engine serve:", err)
		return 1
	}
	return 0
}

func serveContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	return signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
}

// serveOffline runs on the stopped server's database: a backup to backup,
// or else the upgrade's hold.
func serveOffline(db, tokenPath, backup string, hold upgradeHold, e Env) int {
	if _, err := control.ReadCredential(tokenPath); err != nil {
		fmt.Fprintf(e.Err, "engine serve: operator credential %s: %v\n", tokenPath, err)
		return 1
	}
	store, err := control.Open(db)
	if err != nil {
		fmt.Fprintln(e.Err, "engine serve:", err)
		return 1
	}
	defer closeStore(store, e)
	if backup == "" {
		return hold.write(store, e)
	}
	ctx, stop := serveContext(e.Context)
	defer stop()
	if err = store.Backup(ctx, backup); err != nil {
		fmt.Fprintln(e.Err, "engine serve backup:", err)
		return 1
	}
	return 0
}

func closeStore(store *control.Store, e Env) {
	if err := store.Close(); err != nil {
		fmt.Fprintln(e.Err, "engine serve close:", err)
	}
}

// wire connects the command service, the coordinator, the session view's
// observer, the host-status board and the loop of the initiatives' sessions.
func wire(store *control.Store, url string, e Env) (control.Service, *controlrun.Coordinator, *controlrun.Observer, *controlrun.Sessions) {
	service := control.Service{Store: store, BalanceDefaults: balanceDefaults(e.Home), CheckAPIKey: apiKeyCheck(e), CheckAPIKeyHost: apiKeyHostCheck(e), CheckDocument: documentCheck,
		Logf: func(format string, args ...any) { fmt.Fprintf(e.Err, format+"\n", args...) }}
	c := newCoordinator(service, url, e)
	obs := newObserver(store, e)
	service.Reconcile = c.ConfirmEnded
	service.CheckWork, service.CheckUnchanged = c.CheckWork, c.CheckUnchanged
	service.BranchTip = branchTip(e.Home, session.RunCommandWithin(20*time.Second))
	sessions := newSessions(url, e)
	service.Sight, service.SessionChanged = sessions.Sight, sessions.Kick
	service.Observe = func(attempt string) control.Observation {
		if s := sessions.Sight(attempt); s.State != "unknown" {
			return control.Observation{State: s.State, Seen: s.At}
		}
		return obs.Observation(attempt)
	}
	board := &controlrun.HostBoard{}
	service.StatusPass = board.StatusPass
	service.Hosts, service.PlacementWait = board.Status, board.PlacementWait
	service.RecoveryPolicy = c.RecoveryStatus
	c.Service = service
	c.Observer, c.Board = obs, board
	sessions.Service = service
	return service, c, obs, sessions
}

// newSessions is the loop that keeps the initiatives' sessions.
func newSessions(url string, e Env) *controlrun.Sessions {
	ctx := e.Context
	if ctx == nil {
		ctx = context.Background()
	}
	l := controlrun.NewSessions()
	l.URL, l.Client = url, hostClients(ctx, e, 7*time.Minute)
	l.Config = func() (*hosts.Config, hosts.Host, error) { return hosts.Open(hosts.ConfigDir(e.Home)) }
	l.Harness = func(cfg *hosts.Config, h hosts.Host) string {
		return conversationHarness(registry.New(harness.Env{}), cfg, h)
	}
	l.Compact = func(name string) string {
		if names, ok := conversationsOf(name); ok {
			return names.Compact()
		}
		return ""
	}
	l.Clear = func(name string) string {
		if names, ok := conversationsOf(name); ok {
			return names.Clear()
		}
		return ""
	}
	l.Logf = func(format string, args ...any) { fmt.Fprintf(e.Err, format+"\n", args...) }
	return l
}

// conversationsOf is what the adapter of the harness name knows of named
// conversations, false when it has none.
func conversationsOf(name string) (harness.Conversations, bool) {
	a, ok := registry.New(harness.Env{}).Get(name)
	if !ok {
		return nil, false
	}
	return a.Conversations()
}

// documentCheck is the service's CheckDocument, by the harness's adapter.
func documentCheck(name, address string) error {
	names, ok := conversationsOf(name)
	if !ok {
		return fmt.Errorf("harness %q keeps no documents", name)
	}
	return names.CheckDocument(address)
}

// conversationHarness is the harness that h runs and that holds a named
// conversation: the default one, if it can, or "" when none can.
func conversationHarness(all harness.Adapters, cfg *hosts.Config, h hosts.Host) string {
	found := ""
	for _, name := range all.Names() {
		a, _ := all.Get(name)
		if _, ok := a.Conversations(); !ok || !h.Runs(name) {
			continue
		}
		if found == "" || name == cfg.DefaultHarness {
			found = name
		}
	}
	return found
}

func newCoordinator(service control.Service, url string, e Env) *controlrun.Coordinator {
	ctx := e.Context
	if ctx == nil {
		ctx = context.Background()
	}
	hostExec := session.ExecContext(ctx, 30*time.Second)
	c := &controlrun.Coordinator{Service: service, URL: url, Home: e.Home, Logf: func(format string, args ...any) { fmt.Fprintf(e.Err, format+"\n", args...) }}
	c.Client = hostClients(ctx, e, 7*time.Minute)
	c.DiagnosisClient = hostClients(ctx, e, controlrun.DiagnosisLimit)
	c.Recovery = controlrun.RecoveryClasses()
	c.Ready = &controlrun.Readiness{Client: c.Client, Logf: c.Logf}
	c.Wake = func(s reconcile.Session, text string) error {
		return inWindow(ctx, e.Home, hostExec, s, func(tm *session.Tmux, id string) error { return tm.Type(id, text) })
	}
	c.Rewake = func(s reconcile.Session, text string, logged func(string) error) error {
		return inWindow(ctx, e.Home, hostExec, s, func(tm *session.Tmux, id string) error { return tm.Resend(id, text, logged) })
	}
	// A resume sends continue, or Enter alone for text already left unsent,
	// logging whichever it submits first.
	c.Resume = func(s reconcile.Session, logged func(string) error) error {
		return inWindow(ctx, e.Home, hostExec, s, func(tm *session.Tmux, id string) error { return tm.Submit(id, controlrun.ResumeText, logged) })
	}
	return c
}

// inWindow runs keys against the session's window, on its host, once a read
// shows it is still that session's and live.
func inWindow(ctx context.Context, home string, hostExec session.Runner, s reconcile.Session, keys func(*session.Tmux, string) error) error {
	cfg, local, err := hosts.Open(hosts.ConfigDir(home))
	if err != nil {
		return err
	}
	h := cfg.Hosts[s.Host]
	tm := session.New()
	tm.Run, tm.Home = session.ExecContextIn(ctx, 30*time.Second, home), home
	if h.Name != local.Name {
		tm = &session.Tmux{Bin: "tmux", Run: remote.TmuxRunner(hostExec, h.Address), Sleep: time.Sleep}
	}
	wins, err := tm.Windows()
	if err != nil {
		return err
	}
	for _, w := range wins {
		if w.ID == s.WindowID && w.Name == s.Name && !w.Dead {
			return keys(tm, w.ID)
		}
	}
	return fmt.Errorf("execution window changed")
}

// hostClients reaches each configured host, bounding every host command by limit.
func hostClients(ctx context.Context, e Env, limit time.Duration) func(hosts.Host) remote.Client {
	hostExec := session.ExecContext(ctx, 30*time.Second)
	return func(h hosts.Host) remote.Client {
		name, _ := hosts.ReadHostName(hosts.ConfigDir(e.Home) + "/host")
		if h.Name == name {
			tm := session.New()
			tm.Run, tm.Home = session.ExecContextIn(ctx, 30*time.Second, e.Home), e.Home
			return remote.Local{Deps: hostops.Deps{Home: e.Home, Context: ctx, RunWithin: session.RunCommandContext, Run: session.RunCommandContext(ctx, limit), Probe: session.RunCommandContext(ctx, min(limit, session.ProbeLimit)),
				Teardown: session.RunCommandContext(ctx, min(limit, session.TeardownLimit)), Exec: hostExec, Tmux: tm, Getenv: e.Getenv, Now: time.Now, JoinRemote: true,
				Harnesses: registry.New(harness.Env{Exec: hostExec, Home: e.Home, Getenv: e.Getenv, Now: time.Now})}}
		}
		return remote.SSH{Name: h.Name, Address: h.Address, Exec: remote.ExecContext(ctx, limit)}
	}
}

// newObserver samples active attempts for the session view, with a short host-read limit.
func newObserver(store *control.Store, e Env) *controlrun.Observer {
	ctx := e.Context
	if ctx == nil {
		ctx = context.Background()
	}
	return &controlrun.Observer{Store: store, Client: hostClients(ctx, e, time.Minute),
		Config: func() (*hosts.Config, error) { cfg, _, err := hosts.Open(hosts.ConfigDir(e.Home)); return cfg, err },
		Logf:   func(format string, args ...any) { fmt.Fprintf(e.Err, format+"\n", args...) }}
}

// background runs every loop until shutdown and returns when all have stopped.
func background(loops ...func(context.Context)) func(context.Context) {
	return func(ctx context.Context) {
		var wg sync.WaitGroup
		for _, loop := range loops {
			wg.Go(func() { loop(ctx) })
		}
		wg.Wait()
	}
}

// Serve shuts down HTTP and the coordinator before its caller closes storage.
func Serve(ctx context.Context, ln net.Listener, handler http.Handler, coordinate func(context.Context)) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: time.Minute, MaxHeaderBytes: 16 << 10}
	done := make(chan struct{})
	go func() { defer close(done); coordinate(ctx) }()
	errs := make(chan error, 1)
	go func() { errs <- server.Serve(ln) }()
	var err error
	select {
	case <-ctx.Done():
	case err = <-errs:
	}
	cancel()
	shutdown, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	if e := server.Shutdown(shutdown); e != nil {
		_ = server.Close()
		if err == nil {
			err = e
		}
	}
	<-done
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// upgradeHold is `engine serve --upgrade-hold`: the run, its commit and the
// hosts it holds, written to the stopped server's store by the engine the
// upgrade just activated, so the restarted server's first pass places
// nothing on a host the upgrade has not set up.
type upgradeHold struct{ run, commit, hosts string }

func (h upgradeHold) write(store *control.Store, e Env) int {
	names := strings.Split(h.hosts, ",")
	if h.hosts == "" || slices.Contains(names, "") {
		fmt.Fprintln(e.Err, "engine serve --upgrade-hold: name the held hosts with --hosts <host>,…")
		return 2
	}
	if err := (control.Service{Store: store}).HoldForUpgrade(h.run, h.commit, names); err != nil {
		fmt.Fprintln(e.Err, "engine serve --upgrade-hold:", err)
		return 1
	}
	return 0
}
