package controlcmd

import (
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

func TestPlanningCommands(t *testing.T) {
	t.Parallel()
	for _, command := range []string{"engine plan session open", "engine plan approve <plan> --quote", quietUsage} {
		_, after, ok := strings.Cut(Usage, command)
		line, _, _ := strings.Cut(after, "\n")
		if !ok || !strings.Contains(line, "any work session") {
			t.Errorf("help should grant %s to any work session", command)
		}
	}
	for args, op := range map[string]string{"open p1": control.OpPlanningOpen, "close": control.OpPlanningClose, "close p1": control.OpPlanningClose, "open": "", "restart p1": "", "close p1 p2": ""} {
		r, err := Parse(strings.Fields("plan session "+args+" --request-key test"), Env{})
		if (err != nil) != (op == "") || err == nil && (r.Op != op || r.Key != "test" || (args == "close") != (r.ID == "")) {
			t.Errorf("%s: %+v %v", args, r, err)
		}
	}
}
