package controlcmd

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/dinoderek/engine/internal/control"
)

// whyOps take a why as their body: the stops, a task's move, and what drops work, brings it
// back or hides it.
var whyOps = []string{"stop", "task-stop", "task-move", "cancel", "task-cancel", "drop", "reopen", "delete", "restore", control.KindOverride}

// whyFlags are the --why and --why-file of an ask or one of whyOps, as given.
type whyFlags struct {
	given []string
	value string
	path  string
}

func (w *whyFlags) text(v string) error {
	w.given, w.value = append(w.given, "--why"), v
	return nil
}

func (w *whyFlags) file(v string) error {
	w.given, w.path = append(w.given, "--why-file"), v
	return nil
}

// askParts makes an ask's text its lead and its why, from --why or
// --why-file, its detail: the server joins them into the body. The why
// of whyOps is their body.
func askParts(r *control.Request, why whyFlags, in io.Reader) error {
	reason := slices.Contains(whyOps, r.Op)
	if len(why.given) > 0 && r.Op != "ask" && !reason {
		return fmt.Errorf("--why and --why-file are only for ask, stop, task move, drop, reopen, delete, restore and override")
	}
	if len(why.given) > 1 {
		return fmt.Errorf("give the why once: --why or --why-file")
	}
	if r.Op != "ask" && len(why.given) == 0 {
		return nil
	}
	detail := why.value
	if why.path != "" {
		text, err := readText(why.path, in)
		if err != nil {
			return err
		}
		detail = text
	}
	if reason {
		r.Body = strings.TrimSpace(detail)
		return nil
	}
	r.Lead, r.Detail, r.Body = strings.TrimSpace(r.Body), strings.TrimSpace(detail), ""
	return nil
}

// stdinBody is body, read from standard input when it is "-". Standard input
// holds one text, so it cannot give both an ask's lead and its why.
func stdinBody(body string, why whyFlags, in io.Reader) (string, error) {
	if body != "-" {
		return body, nil
	}
	if why.path == "-" {
		return "", fmt.Errorf("standard input gives the lead or the why, not both")
	}
	return readText("-", in)
}
