package controlcmd

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/harness/registry"
	"github.com/dinoderek/engine/internal/hosts"
)

const sessionUsage = "         (--host, the operator's alone, is where its session is kept; an empty --host= is the default)\n" +
	"       engine initiative say <initiative> <text...|->   (a comment, which its session is pointed to)\n" +
	"       engine initiative session open|close|show <initiative>   (open also applies a changed host, as a new conversation)\n" +
	"       engine initiative session restart <initiative>   (has it save, then go on in a new conversation from the brief)\n" +
	"       engine initiative session attach <initiative> [<conversation>]   (keeps a copy of a conversation on this host: the calling session's, without one)\n" +
	"       engine initiative settings [host <host>]   (the default host; an empty one is the server's own)\n"

const (
	// sessionOpens is how long open and attach wait for the window, and
	// addressShows how much longer for the conversation's address.
	sessionOpens = 2 * time.Minute
	addressShows = 20 * time.Second
	sessionLook  = time.Second
)

// sessionMain is `engine initiative session`.
func sessionMain(args []string, e Env) int {
	r, asJSON, err := parseSession(args)
	if err != nil {
		fmt.Fprintf(e.Err, "engine initiative session: %v\n%s", err, initiativeUsage)
		return 2
	}
	if r.Op == control.OpSessionAttach {
		if r.Session, err = conversationHere(e, r.Body); err != nil {
			fmt.Fprintln(e.Err, "engine initiative session attach:", err)
			return 1
		}
		r.Body = ""
	}
	out, code := callServer(e, "engine initiative session", r)
	if code != 0 {
		return code
	}
	if r.Op == control.OpSessionOpen || r.Op == control.OpSessionAttach {
		if out, code = awaitSession(e, out, r.ID); code != 0 {
			return code
		}
	}
	if err = printSession(e.Out, out, asJSON); err != nil {
		fmt.Fprintln(e.Err, "engine initiative session:", err)
		return 1
	}
	return 0
}

// sessionOps are the session commands' operations.
var sessionOps = map[string]string{"open": control.OpSessionOpen, "close": control.OpSessionClose, "attach": control.OpSessionAttach, "restart": control.OpSessionRestart, "show": control.OpInitiative}

// parseSession reads a session command. An attach's conversation, when it
// names one, is the request's body.
func parseSession(args []string) (control.Request, bool, error) {
	if len(args) == 0 || sessionOps[args[0]] == "" {
		return control.Request{}, false, fmt.Errorf("it supports open, close, attach, restart or show")
	}
	r := control.Request{Op: sessionOps[args[0]]}
	fs := flag.NewFlagSet("engine initiative session", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	asJSON := fs.Bool("json", false, "")
	fs.StringVar(&r.Key, "request-key", "", "")
	flags, pos := splitFlags(args[1:])
	if err := fs.Parse(flags); err != nil {
		return r, false, err
	}
	if len(pos) == 0 {
		return r, false, fmt.Errorf("%s names an initiative", args[0])
	}
	r.ID, pos = pos[0], pos[1:]
	if args[0] == "attach" && len(pos) == 1 {
		r.Body, pos = pos[0], nil
	}
	if len(pos) > 0 {
		return r, false, fmt.Errorf("unexpected arguments")
	}
	if args[0] == "show" && r.Key != "" {
		return r, false, fmt.Errorf("only a write takes --request-key")
	}
	if args[0] != "show" {
		r.Key = cmp.Or(r.Key, control.Secret())
	}
	return r, *asJSON, nil
}

// conversationHere finds the conversation id on this host, or, when it is
// empty, the calling session's own: where it was started, by its harness's
// own record of it and not by the shell's directory, which a cd changes.
func conversationHere(e Env, id string) (*control.SessionSource, error) {
	_, local, err := hosts.Open(hosts.ConfigDir(e.Home))
	if err != nil {
		return nil, fmt.Errorf("this host keeps no sessions: %w", err)
	}
	all := e.Harnesses
	if all == nil {
		all = registry.New(harness.Env{Home: e.Home, Getenv: e.Getenv})
	}
	var failed []error
	for _, name := range all.Names() {
		a, _ := all.Get(name)
		names, ok := a.Conversations()
		if !ok {
			continue
		}
		own := cmp.Or(id, names.Calling())
		if own == "" {
			continue
		}
		dir, err := names.Dir(own)
		if err == nil {
			_, err = os.Stat(dir)
		}
		if err != nil {
			failed = append(failed, fmt.Errorf("%s: %w", name, err))
			continue
		}
		return &control.SessionSource{Conversation: own, Dir: dir, Host: local.Name, Harness: name}, nil
	}
	if len(failed) == 0 {
		return nil, fmt.Errorf("no session's shell runs this: name the conversation")
	}
	return nil, errors.Join(failed...)
}

// awaitSession waits for the session loop to open the session, whose record
// out holds, and then a little for the address its harness gives it. What it
// returns may still be waiting: the loop goes on without it.
func awaitSession(e Env, out control.Response, id string) (control.Response, int) {
	ctx := e.Context
	if ctx == nil {
		ctx = context.Background()
	}
	until, opened := e.Retry.now().Add(sessionOpens), false
	for {
		k := keptOf(out)
		if k == nil || k.Waiting != "" || !k.Open {
			return out, 0
		}
		if k.Opened() {
			if k.Sight.Address != "" {
				return out, 0
			}
			if !opened {
				until, opened = e.Retry.now().Add(addressShows), true
			}
		}
		if !e.Retry.now().Before(until) || e.Retry.sleep(ctx, sessionLook) != nil {
			return out, 0
		}
		var code int
		if out, code = callServer(e, "engine initiative session", control.Request{Op: control.OpInitiative, ID: id}); code != 0 {
			return out, code
		}
	}
}

func keptOf(out control.Response) *control.SessionView {
	if out.Initiative == nil {
		return nil
	}
	return out.Initiative.Kept
}

func printSession(w io.Writer, out control.Response, asJSON bool) error {
	if out.Initiative == nil {
		return fmt.Errorf("the server sent no initiative")
	}
	k := out.Initiative.Kept
	if asJSON {
		return writeJSON(w, k)
	}
	if k == nil {
		_, err := fmt.Fprintf(w, "%s has no session: engine initiative session open %s\n", cmp.Or(out.Initiative.Item.Name, out.Initiative.Item.ID), out.Initiative.Item.ID)
		return err
	}
	_, err := io.WriteString(w, sessionText(*k))
	return err
}

// sessionText is a session as `engine initiative session` and `show` print it.
func sessionText(k control.SessionView) string {
	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, "   "+format+"\n", args...) }
	switch {
	case !k.Open:
		line("%s — closed", k.Name)
	case k.Opened():
		line("%s — open on %s · %s · since %s", k.Name, summaryText(k.Host), summaryText(k.Sight.State), k.OpenedAt.UTC().Format("02 Jan 15:04 UTC"))
		if k.Sight.WaitingFor != "" {
			line("It waits for %s", summaryText(k.Sight.WaitingFor))
		}
		if k.Sight.Address != "" {
			line("Carry on at %s", summaryText(k.Sight.Address))
		} else {
			line("Carry on in the harness's apps, where it is called %s", k.Name)
		}
		if k.Plan == "" {
			line("or here with engine attach %s", k.Initiative)
		} else {
			line("End with engine plan session close %s", k.Plan)
		}
	default:
		line("%s — not open", k.Name)
		line("Why: %s", cmp.Or(summaryText(k.Waiting), "it is about to open"))
	}
	if k.Restart != nil {
		line("It starts a new conversation once it has saved")
	}
	if s := k.Source; s != nil {
		line("A copy of conversation %s, in %s on %s", summaryText(s.Conversation), summaryText(s.Dir), summaryText(s.Host))
	}
	for _, left := range k.Left {
		line("The window before it is still to be closed on %s", summaryText(left.Host))
	}
	if k.Worktree != "" {
		line("Its last worktree is %s", summaryText(k.Worktree))
	}
	return b.String()
}

// initiativeSettings is `engine initiative settings`.
func initiativeSettings(args []string, e Env) int {
	r := control.Request{Op: control.OpInitiativeSettings}
	fs := flag.NewFlagSet("engine initiative settings", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&r.Key, "request-key", "", "")
	flags, pos := splitFlags(args)
	err := fs.Parse(flags)
	switch {
	case err != nil:
	case slices.Equal(pos, nil) && r.Key == "":
	case len(pos) == 2 && pos[0] == "host":
		r.Op, r.Body, r.Key = control.OpInitiativeSettingsChange, pos[1], cmp.Or(r.Key, control.Secret())
	default:
		err = fmt.Errorf("it takes nothing, or host and a host's name")
	}
	if err != nil {
		fmt.Fprintf(e.Err, "engine initiative settings: %v\n%s", err, initiativeUsage)
		return 2
	}
	out, code := callServer(e, "engine initiative settings", r)
	if code != 0 {
		return code
	}
	if out.InitiativeSettings == nil {
		fmt.Fprintln(e.Err, "engine initiative settings: the server sent none")
		return 1
	}
	fmt.Fprintf(e.Out, "host  %s\n", cmp.Or(summaryText(out.InitiativeSettings.Host), "(the server's own)"))
	return 0
}
