// Package codex is the Codex adapter.
//
// A session runs joined to engine's own remote-control daemon when it can,
// so the ChatGPT and Codex apps list it, else embedded in its window. A
// joined session runs in engine's Codex home, whose config.toml trusts its
// folder; an embedded one runs in the host's own Codex home, with engine's
// profile for the session, which the launch selects with -p, trusting its
// folder, so the user's config.toml is never edited. Either way it runs the
// hooks of engine's Codex plugin without Codex's per-hash hook trust, whose
// review prompt would stop an unattended launch. The bypass is per invocation
// and covers every enabled hook, the operator's and the repo's too, as a
// Claude Code session runs a repo's hooks once its folder is trusted.
//
// A joined session differs from an embedded one (as of Codex 0.164.0), which
// is why the two launch differently. The agent and its hooks run inside the
// daemon and see its environment, not the window's: -c
// shell_environment_policy.set reaches the agent's commands, but not the
// hooks, which get only the event. The session's profile (-p) is ignored, and
// folder trust comes only from the daemon's config.toml, one entry per folder
// (a -c projects."…".trust_level does not stop the prompt, joined or not).
// Writable roots and --add-dir are refused with --remote, so the daemon's
// config.toml holds them; network access, auto-review and the sandbox mode
// still work from -c. The daemon is named after the host, and Codex has
// no flag that names a session, so the thread is titled after it starts.
//
// Codex has no session list engine can ask, so a session's state comes from
// the state file its hooks write, supplemented by the daemon's stored turns
// (a usage-limit failure) and the account's rate limits. A joined session's
// hooks find their run by the event's cwd; the state hook then labels its
// thread. Codex's notify setting is unused: it holds a single program, which
// other tools already claim.
package codex

import (
	"context"
	"encoding/json"
	"path/filepath"

	"github.com/dinoderek/engine/internal/harness"
)

// Name is the harness's name.
const Name = "codex"

// Options replace the adapter's reads of Codex's app-server, for tests.
type Options struct {
	// Quota reads account/rateLimits/read in a Codex home. Nil starts a
	// short-lived app-server.
	Quota func(ctx context.Context, bin, home string) (json.RawMessage, error)
	// Turns reads the newest stored turn of each thread, without resuming
	// it. Nil starts a short-lived app-server.
	Turns func(ctx context.Context, bin, home string, ids []string) (map[string]json.RawMessage, error)
	// Label titles a thread and files it under a project, through the
	// daemon serving home. Nil uses `codex app-server proxy`.
	Label func(ctx context.Context, bin, home string, req LabelRequest) error
}

// Adapter is the Codex adapter.
type Adapter struct {
	env  harness.Env
	opts Options
}

// New is the adapter, reading and running through env.
func New(env harness.Env, opts Options) Adapter {
	if opts.Quota == nil {
		opts.Quota = readRateLimits
	}
	if opts.Turns == nil {
		opts.Turns = readTurns
	}
	if opts.Label == nil {
		opts.Label = labelThroughDaemon
	}
	return Adapter{env: env, opts: opts}
}

// Name is "codex".
func (Adapter) Name() string { return Name }

// Session is the launch of the session called name, whose embedded profile
// is named after it.
func (a Adapter) Session(name string) harness.Launcher {
	return launcher{Adapter: a, profile: Profile(name)}
}

// Conversations is false: Codex gives a new session an ID of its own, so
// engine cannot name one.
func (Adapter) Conversations() (harness.Conversations, bool) { return nil, false }

// HookedState is true: only the hooks say what a Codex session does.
func (Adapter) HookedState() bool { return true }

// CheckKickoff is a Codex check session's first message: Codex reads files
// through its shell, and the skill comes from engine's Codex plugin.
func (Adapter) CheckKickoff(marker string) string {
	return "This is engine's preflight check, not a task: do exactly these steps, in order, and nothing else. " +
		"1. Read the SKILL.md of the engine plugin's engine skill. " +
		"2. Run `echo ok > " + marker + "`, then `cat " + marker + "`. " +
		"3. Run `gh api user --jq .login`. " +
		"4. Run `engine version`. " +
		"5. Run `echo done >> " + marker + "`. " +
		"6. Run `cd \"$HOME\" && tmux kill-window -t \"$TMUX_PANE\"`. " +
		"If a step is denied, skip it and go on."
}

// home is the host's own Codex home, which an embedded session runs in.
func (a Adapter) home() string { return Home(a.env.Var, a.env.Home) }

// HomeDir is engine's own Codex home, under home: the config, login link,
// plugin and app-server daemon that engine setup prepares for engine's Codex
// sessions to join, apart from the operator's own Codex home.
const HomeDir = ".local/share/engine/codex"

// EngineHome is engine's own Codex home, where engine setup runs engine's
// daemon.
func EngineHome(home string) string {
	return filepath.Join(home, filepath.FromSlash(HomeDir))
}

func (a Adapter) engineHome() string   { return EngineHome(a.env.Home) }
func (a Adapter) engineConfig() string { return filepath.Join(a.engineHome(), "config.toml") }

var _ harness.Adapter = Adapter{}

// RunsOnAPIKey is true: a Codex session can run on a named API key.
func (Adapter) RunsOnAPIKey() bool { return true }
