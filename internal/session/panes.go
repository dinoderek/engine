package session

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Pane is a pane of the tmux server, in any session. Its ID stays its own
// when the operator renames or moves its window, or splits it.
type Pane struct {
	ID string
	// Window is the ID of the window it is in, and Name that window's name.
	Window, Name string
	Dead         bool
	// ExitCode is a dead pane's, or nil when a signal ended it.
	ExitCode *int
}

// Panes lists every pane of the server, none when no server runs.
func (t *Tmux) Panes() ([]Pane, error) {
	out, err := t.tmux("list-panes", "-a", "-F", "#{pane_id}|#{window_id}|#{pane_dead}|#{pane_dead_status}|#{window_name}")
	var exit *ExitError
	if errors.As(err, &exit) && noServer(exit.Stderr) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var panes []Pane
	for line := range strings.Lines(out) {
		f := strings.SplitN(strings.TrimRight(line, "\n"), "|", 5)
		if len(f) != 5 {
			return nil, fmt.Errorf("tmux list-panes: unexpected line %q", line)
		}
		p := Pane{ID: f[0], Window: f[1], Dead: f[2] == "1", Name: f[4]}
		if code, err := strconv.Atoi(f[3]); p.Dead && err == nil {
			p.ExitCode = &code
		}
		panes = append(panes, p)
	}
	return panes, nil
}

// PaneScreen is what the pane shows, as Screen is what a window does.
func (t *Tmux) PaneScreen(pane string) (string, error) {
	return t.tmux("capture-pane", "-p", "-e", "-t", pane)
}

// KillPane closes one pane, and its window with the last.
func (t *Tmux) KillPane(pane string) error {
	_, err := t.tmux("kill-pane", "-t", pane)
	return err
}

// KillWindow closes the window with id, in whatever session it is.
func (t *Tmux) KillWindow(id string) error {
	_, err := t.tmux("kill-window", "-t", id)
	return err
}
