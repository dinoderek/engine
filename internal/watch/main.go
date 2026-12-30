package watch

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/recovery"
	"github.com/dinoderek/engine/internal/serverops"
	"github.com/dinoderek/engine/internal/telegram"
)

// Usage is the command's usage line.
const Usage = "usage: engine watch --chat <id>\n"

// Caller is the operator's control client.
type Caller interface {
	Call(context.Context, control.Request) (control.Response, error)
}

// Env is the command's boundary. Tests replace each part.
type Env struct {
	Home string
	Err  io.Writer
	// Connect is the operator's control client, as every server command
	// builds it.
	Connect func() (Caller, error)
	// TelegramURL and TelegramHTTP replace the Bot API's origin and
	// transport; empty and nil are the real ones.
	TelegramURL  string
	TelegramHTTP *http.Client
	Now          func() time.Time
	// Context ends the watch; nil ends it on an interrupt or SIGTERM.
	Context context.Context
	// Wait paces the passes; nil waits on the clock.
	Wait func(context.Context, time.Duration) bool
	// Service reaches the server's unit and Diagnose runs a diagnosis on
	// this host; without both the watcher only alerts.
	Service  Service
	Diagnose func(hostops.DiagnoseRequest) (hostops.Diagnosis, error)
}

// Service reads and starts the server's unit through its host
// (serverops.Control).
type Service interface {
	Read() (serverops.Unit, error)
	Start() error
}

// probe is the call each pass makes: an authenticated read that every
// server version answers. A listener that answers but whose commands hang
// fails it, as a plain connect would not.
var probe = control.Request{Op: "list", State: "repo"}

// Main runs `engine watch --chat <id>` until its context ends. It exits 2 on
// bad flags and 1 when it cannot start.
func Main(args []string, env Env) int {
	fs := flag.NewFlagSet("engine watch", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	chatFlag := fs.String("chat", "", "")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		fmt.Fprint(env.Err, Usage)
		return 2
	}
	chat, err := strconv.ParseInt(*chatFlag, 10, 64)
	if err != nil || chat == 0 {
		fmt.Fprintf(env.Err, "engine watch: --chat must be the Telegram chat ID, not %q\n%s", *chatFlag, Usage)
		return 2
	}
	w, err := build(env, chat)
	if err != nil {
		fmt.Fprintln(env.Err, "engine watch:", err)
		return 1
	}
	ctx := env.Context
	if ctx == nil {
		var stop context.CancelFunc
		ctx, stop = signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
	}
	fmt.Fprintf(env.Err, "engine watch: calling the server on %s every %s\n", w.Host, Interval)
	w.Run(ctx, env.Wait)
	return 0
}

// build is the watcher for the server's host in hosts.toml, sending to chat
// with the token copy setup wrote.
func build(env Env, chat int64) (*Watcher, error) {
	dir := hosts.ConfigDir(env.Home)
	cfg, err := hosts.Load(filepath.Join(dir, "hosts.toml"))
	if err != nil {
		return nil, err
	}
	server, err := cfg.ServerHost()
	if err != nil {
		return nil, err
	}
	tokenPath := filepath.Join(dir, hosts.WatchTokenFile)
	token, err := control.ReadCredential(tokenPath)
	if err != nil {
		return nil, fmt.Errorf("the bot token copy %s: %w; rerun engine setup", tokenPath, err)
	}
	client, err := env.Connect()
	if err != nil {
		return nil, err
	}
	bot := telegram.Bot{Token: token, BaseURL: env.TelegramURL, HTTP: env.TelegramHTTP}
	now := env.Now
	if now == nil {
		now = time.Now
	}
	return &Watcher{
		Host: server.Name,
		Probe: func(ctx context.Context) error {
			_, err := client.Call(ctx, probe)
			return err
		},
		Settings: func(ctx context.Context) (control.ReportSettings, error) {
			out, err := client.Call(ctx, control.Request{Op: control.OpReportSettings})
			if err != nil || out.ReportSettings == nil {
				return control.ReportSettings{}, err
			}
			return *out.ReportSettings, nil
		},
		Send: func(ctx context.Context, text string, silent bool) error {
			return bot.Send(ctx, chat, text, silent)
		},
		Now:       now,
		StatePath: filepath.Join(env.Home, StateFile),
		Logf:      func(format string, args ...any) { fmt.Fprintf(env.Err, format+"\n", args...) },
		Recovery:  recoveryFor(env, client, cfg),
	}, nil
}

// recoveryFor is the server class's recovery on this host: its policy read
// from hosts.toml on each use, the server's own policy revision read through
// recovery status, and outages reported with a key of their identity.
func recoveryFor(env Env, client Caller, cfg *hosts.Config) *Recovery {
	if env.Service == nil || env.Diagnose == nil {
		return nil
	}
	dir := hosts.ConfigDir(env.Home)
	return &Recovery{
		Policy: func() (recovery.Policy, error) {
			c, err := hosts.Load(filepath.Join(dir, "hosts.toml"))
			switch {
			case err != nil:
				return recovery.Policy{}, err
			case c.RecoveryErr != nil:
				return recovery.Policy{}, c.RecoveryErr
			}
			return c.Recovery, nil
		},
		Revision: func(ctx context.Context) (string, error) {
			out, err := client.Call(ctx, control.Request{Op: "recovery-status"})
			if err != nil || out.Recovery == nil {
				return "", err
			}
			if p := out.Recovery.Policy; p != nil && p.Read && p.Error == "" {
				return p.Revision, nil
			}
			return "", nil
		},
		Unit: env.Service.Read, Start: env.Service.Start,
		Diagnose: env.Diagnose, Harness: diagnostician(dir, cfg),
		Report: func(ctx context.Context, rep control.OutageReport) error {
			_, err := client.Call(ctx, control.Request{Op: "outage-report", Key: "outage/" + rep.Outage, Outage: &rep})
			return err
		},
	}
}

// diagnostician is the harness a diagnosis runs with on this host: the
// default harness when the host runs it, else its first, else none.
func diagnostician(dir string, cfg *hosts.Config) string {
	name, err := hosts.ReadHostName(filepath.Join(dir, "host"))
	h, ok := cfg.Hosts[name]
	switch {
	case err != nil || !ok || len(h.Harnesses) == 0:
		return ""
	case h.Runs(cfg.DefaultHarness):
		return cfg.DefaultHarness
	}
	return h.Harnesses[0]
}
