package controlrun

import (
	"fmt"

	"github.com/dinoderek/engine/internal/control"
)

// pointer is the line that has w's session read its comments. It says whether
// the operator wrote any of them, and never holds their text.
func pointer(w control.SessionWork) string {
	n, what, operators := len(w.Comments), "a comment", 0
	if n > 1 {
		what = fmt.Sprintf("%d comments", n)
	}
	for _, u := range w.Comments {
		if u.Author == "operator" {
			operators++
		}
	}
	who := "The operator"
	switch {
	case operators == 0:
		who = "Sessions of its plans, not the operator,"
	case operators < n:
		who = "The operator and sessions of its plans"
	}
	return fmt.Sprintf("%s left %s on %s. Read them with: engine updates %s --after %d", who, what, w.Item.ID, w.Item.ID, w.Comments[0].ID-1)
}
