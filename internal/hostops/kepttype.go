package hostops

import (
	"errors"
	"slices"
	"strings"
	"unicode"

	"github.com/dinoderek/engine/internal/session"
)

// TypeSessionRequest types one line into a kept session: a message, or a
// command of the harness's, such as one that compacts the conversation.
type TypeSessionRequest struct {
	Name string `json:"name"`
	// Request is the caller's key for this line: the same request again
	// types nothing more.
	Request string `json:"request"`
	Text    string `json:"text"`
}

// TypedSession is session-type's reply: the line was typed and sent, unless
// Unconfirmed.
type TypedSession struct {
	SHA256 string `json:"sha256"`
	// Repeated is true when an earlier call with the same request typed it.
	Repeated bool `json:"repeated,omitempty"`
	// Unconfirmed is true when the line may still be in the input, unsent,
	// as when a dialog opened over it. Warning says why, in the call that
	// typed it. The operator sends it or clears it: no call types it again.
	Unconfirmed bool   `json:"unconfirmed,omitempty"`
	Warning     string `json:"warning,omitempty"`
}

// maxTyped bounds a typed line, which the input box must show before it is
// sent: a harness may show a longer one as a placeholder.
const maxTyped = 500

// TypeSession types the line into the session's window and sends it, once it
// is logged as engine's own. It refuses, typing nothing, when the line could
// reach anything but an empty input: the input holds unsent text, a dialog
// is open, the conversation is being compacted, or the session's state is
// unknown. The line that clears the conversation it refuses while a turn goes
// on too, since nothing keeps what was just said. A line that a dialog overtakes is left unsent, and Unconfirmed.
func TypeSession(d Deps, r TypeSessionRequest) (TypedSession, error) {
	if r.Request == "" || strings.TrimSpace(r.Text) == "" || len(r.Text) > maxTyped || strings.ContainsFunc(r.Text, unicode.IsControl) {
		return TypedSession{}, refuse("typing requires a request key and one line of at most %d bytes, with no control characters", maxTyped)
	}
	if strings.HasPrefix(strings.TrimSpace(r.Text), "!") {
		return TypedSession{}, refuse("a line that starts with ! would run in a shell")
	}
	out := TypedSession{SHA256: session.TextHash(r.Text)}
	err := changeKept(d, r.Name, func(k kept) error {
		if i := slices.IndexFunc(k.Typed, func(l typedLine) bool { return l.Request == r.Request }); i >= 0 {
			out.Repeated, out.Unconfirmed = true, k.Typed[i].Unconfirmed
			return nil
		}
		w, err := k.see(d)
		if err != nil {
			return err
		}
		if !w.alive() {
			return refuse("session %s has no live window", k.Name)
		}
		if err := k.takesText(d, w, r.Text); err != nil {
			return err
		}
		return out.typeLine(d, k, w, r)
	})
	return out, err
}

// typeLine types r into the live window w. The log and the record come first:
// a call that dies while it types is not typed twice.
func (out *TypedSession) typeLine(d Deps, k kept, w keptWindow, r TypeSessionRequest) error {
	before := k.Typed
	typed, err := d.Tmux.TypeLine(w.ID, r.Text, func() error {
		if err := session.LogTyped(k.runDir(d.Home), session.TextHash(r.Text)); err != nil {
			return err
		}
		k.Typed = remember(before, typedLine{Request: r.Request, Unconfirmed: true})
		return k.write(d.Home)
	})
	if typed {
		if out.Unconfirmed = err != nil; out.Unconfirmed {
			out.Warning = err.Error()
			return nil
		}
		k.Typed[len(k.Typed)-1].Unconfirmed = false
		return k.write(d.Home)
	}
	k.Typed = before // nothing was typed: the request may come again
	if werr := k.write(d.Home); werr != nil {
		return errors.Join(err, werr)
	}
	switch {
	case errors.Is(err, session.ErrNoInput):
		return refuse("session %s is at a dialog", k.Name)
	case errors.Is(err, session.ErrUnsent):
		return refuse("the input of session %s holds unsent text", k.Name)
	case errors.Is(err, session.ErrShared):
		return refuse("session %s: %v", k.Name, err)
	}
	return err
}

// takesText refuses a window whose harness would not take text as a message of
// its own, or would lose a turn to it.
func (k kept) takesText(d Deps, w keptWindow, text string) error {
	live, err := k.observe(d, w)
	if err != nil {
		return err
	}
	switch {
	case live.compacting:
		return refuse("the conversation of session %s is being compacted", k.Name)
	case live.state.Dialog || live.state.WaitingFor != "":
		return refuse("session %s is at a dialog", k.Name)
	case live.state.State == "":
		return refuse("the state of session %s is unknown", k.Name)
	case text == live.clears && live.state.State != session.StateWaiting && !live.state.Background:
		return refuse("session %s is working: clearing it would lose the turn", k.Name)
	}
	return nil
}
