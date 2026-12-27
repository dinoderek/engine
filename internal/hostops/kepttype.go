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

// TypedSession is session-type's reply: the line was typed and sent.
type TypedSession struct {
	SHA256 string `json:"sha256"`
	// Repeated is true when an earlier call with the same request typed it.
	Repeated bool `json:"repeated,omitempty"`
}

// maxTyped bounds a typed line, which travels as one argument.
const maxTyped = 16 << 10

// TypeSession types the line into the session's window and sends it, once it
// is logged as engine's own. It refuses, typing nothing, when the line could
// reach anything but an empty input: the input holds unsent text, a dialog
// is open, the conversation is being compacted, or the session's state is
// unknown.
func TypeSession(d Deps, r TypeSessionRequest) (TypedSession, error) {
	if r.Request == "" || strings.TrimSpace(r.Text) == "" || len(r.Text) > maxTyped || strings.ContainsFunc(r.Text, unicode.IsControl) {
		return TypedSession{}, refuse("typing requires a request key and one line of at most %d bytes, with no control characters", maxTyped)
	}
	out := TypedSession{SHA256: session.TextHash(r.Text)}
	err := changeKept(d, r.Name, func(k kept) error {
		if slices.Contains(k.Typed, r.Request) {
			out.Repeated = true
			return nil
		}
		w, err := k.see(d)
		if err != nil {
			return err
		}
		if !w.alive() {
			return refuse("session %s has no live window", k.Name)
		}
		if err := k.takesText(d, w); err != nil {
			return err
		}
		dir := k.runDir(d.Home)
		if err := session.LogTyped(dir, out.SHA256); err != nil {
			return err
		}
		// Recorded first: a call that dies while it types is not typed twice.
		before := k.Typed
		k.Typed = append(slices.Clone(before), r.Request)
		k.Typed = k.Typed[max(len(k.Typed)-keptTyped, 0):]
		if err := k.write(d.Home); err != nil {
			return err
		}
		if err := d.Tmux.Type(w.ID, r.Text); err != nil {
			// What reached the input is unsent text, which refuses a retry.
			k.Typed = before
			return errors.Join(err, k.write(d.Home))
		}
		return nil
	})
	return out, err
}

// takesText refuses a window whose input would not take a line as a message
// of its own.
func (k kept) takesText(d Deps, w keptWindow) error {
	live, err := k.observe(d, w)
	if err != nil {
		return err
	}
	unsent, input := session.InputText(live.screen)
	switch {
	case live.compacting:
		return refuse("the conversation of session %s is being compacted", k.Name)
	case live.state.Dialog || live.state.WaitingFor != "" || !input:
		return refuse("session %s is at a dialog", k.Name)
	case live.state.State == "":
		return refuse("the state of session %s is unknown", k.Name)
	case unsent != "":
		return refuse("the input of session %s holds unsent text", k.Name)
	}
	return nil
}
