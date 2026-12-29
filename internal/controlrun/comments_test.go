package controlrun

import (
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

// The session is told whether the operator wrote what it is to read, and none
// of the text.
func TestThePointerSaysWhoLeftTheComments(t *testing.T) {
	t.Parallel()
	for want, authors := range map[string][]string{
		"The operator left a comment on n1.":                              {"operator"},
		"Sessions of its plans, not the operator, left a comment on n1.":  {"a4"},
		"Sessions of its plans, not the operator, left 2 comments on n1.": {"a4", "a5"},
		"The operator and sessions of its plans left 2 comments on n1.":   {"a4", "operator"},
	} {
		w := control.SessionWork{Item: control.Item{ID: "n1"}}
		for i, author := range authors {
			w.Comments = append(w.Comments, control.Update{ID: 7 + i, Author: author, Body: "secret"})
		}
		if got := pointer(w); !strings.HasPrefix(got, want+" ") || !strings.HasSuffix(got, "engine updates n1 --after 6") || strings.Contains(got, "secret") {
			t.Errorf("%v: %q", authors, got)
		}
	}
}
