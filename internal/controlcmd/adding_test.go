package controlcmd

import (
	"reflect"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

// What waits for a task a session adds is the server's to choose when the
// command names nothing, no task with "none", and the named tasks otherwise.
func TestATaskAddsATaskAndFinishesFromTheCommandLine(t *testing.T) {
	t.Parallel()
	e, _ := environment(t)
	const create = "task create --repo demo --word cache --plan p1 --title Cache --body x"
	for flags, want := range map[string][]string{"": nil, " --waiters none": {}, " --waiters t4,t5": {"t4", "t5"}} {
		r, err := Parse(strings.Fields(create+flags), e)
		if err != nil || r.Op != "create" || !reflect.DeepEqual(r.Waiters, want) {
			t.Errorf("%q: %#v, %v; want %#v", flags, r.Waiters, err, want)
		}
	}
	for _, args := range []string{create + " --waiters=", create + " --waiters t4,,t5", "plan create --repo demo --word x --title X --body x --waiters t4", "task edit t1 --waiters t4"} {
		if r, err := Parse(strings.Fields(args), e); err == nil {
			t.Errorf("%s parsed as %+v", args, r)
		}
	}
	r, err := Parse([]string{"task", "finish", "t3", "--result", "Not worth it", "--request-key", "k"}, e)
	if err != nil || r.Op != control.OpTaskFinish || r.ID != "t3" || r.Result != "Not worth it" || r.Key != "k" {
		t.Errorf("task finish: %+v, %v", r, err)
	}
	if _, err := Parse([]string{"task", "stop", "t3", "--result", "x"}, e); err == nil || !strings.Contains(err.Error(), "task finish") {
		t.Errorf("--result elsewhere: %v", err)
	}
}
