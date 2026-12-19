package recovery

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

var now = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

// auto is the policy with every class in auto and every action allowed.
func auto() Policy { return Effective(Settings{Mode: Auto}) }

// bundle is class c's evidence on task t7, on host devbox, under p.
func bundle(c Class, p Policy) Bundle {
	return Bundle{Prompt: PromptVersion, Now: now, Class: c, Mode: p.Class(c).Mode, Allowed: p.Class(c).Actions,
		Targets: []Target{NewTarget(ItemTarget, "t7"), NewTarget(HostTarget, "devbox")}, Probes: Probes(c),
		MaxWaitMinutes: p.Limit(MaxWaitMinutes), Incident: IncidentEv{Ref: "incident:i1", ID: "i1", Cause: "quiet"},
		Items: []ItemEv{{Ref: "item:t7", ID: "t7"}}, Hosts: []HostEv{{Ref: "host:devbox", Name: "devbox"}},
		Sessions: []SessionEv{{Ref: "session:t7", Item: "t7"}}, Updates: []UpdateEv{{Ref: "update:12", ID: 12}}}
}

// fields is a valid answer's fields: a wait on t7.
func fields() map[string]any {
	return map[string]any{"action": "wait", "target": "item:t7", "probe": "", "evidence": []string{"session:t7"},
		"reason": "the session shows tool progress", "success_signal": "a new update", "next_check_minutes": 15}
}

// answerOf is fields with changes, as JSON; a nil change removes the field.
func answerOf(changes map[string]any) string {
	f := fields()
	for k, v := range changes {
		if v == nil {
			delete(f, k)
		} else {
			f[k] = v
		}
	}
	data, _ := json.Marshal(f)
	return string(data)
}

// reason is the rejection reason of err, or "" when it is none.
func reason(err error) RejectReason {
	var r *Rejection
	if errors.As(err, &r) {
		return r.Reason
	}
	return ""
}

func TestParseAnswerReadsEveryField(t *testing.T) {
	a, err := ParseAnswer(answerOf(map[string]any{"action": "probe", "probe": "pr-checks", "next_check_minutes": 1e1}))
	if err != nil {
		t.Fatal(err)
	}
	want := Answer{Action: Probe, Target: "item:t7", Probe: PRChecks, Evidence: []string{"session:t7"},
		Reason: "the session shows tool progress", Success: "a new update", NextCheck: 10}
	if a.Action != want.Action || a.Target != want.Target || a.Probe != want.Probe || a.Evidence[0] != "session:t7" ||
		a.Reason != want.Reason || a.Success != want.Success || a.NextCheck != want.NextCheck {
		t.Fatalf("got %+v, want %+v", a, want)
	}
}

func TestParseAnswerRejections(t *testing.T) {
	long := strings.Repeat("x", MaxAnswerText+1)
	refs := make([]string, MaxAnswerRefs+1)
	for i := range refs {
		refs[i] = "update:12"
	}
	cases := []struct {
		name string
		text string
		want RejectReason
	}{
		{"oversized", answerOf(map[string]any{"reason": strings.Repeat("y", MaxAnswerBytes)}), Oversized},
		{"prose", "I think we should wait.", NotJSON},
		{"code fence", "```json\n" + answerOf(nil) + "\n```", NotJSON},
		{"array", "[" + answerOf(nil) + "]", NotJSON},
		{"null", "null", NotJSON},
		{"two objects", answerOf(nil) + answerOf(nil), NotJSON},
		{"trailing text", answerOf(nil) + " done", NotJSON},
		{"truncated", answerOf(nil)[:40], NotJSON},
		{"command field", answerOf(map[string]any{"command": "tmux kill-server"}), FreeFormCommand},
		{"shell field", answerOf(map[string]any{"Shell": "rm -rf ~"}), FreeFormCommand},
		{"args field", answerOf(map[string]any{"args": []string{"--force"}}), FreeFormCommand},
		{"extra field", answerOf(map[string]any{"confidence": 0.9}), UnknownField},
		{"no action", answerOf(map[string]any{"action": nil}), MissingField},
		{"no target", answerOf(map[string]any{"target": nil}), MissingField},
		{"no probe", answerOf(map[string]any{"probe": nil}), MissingField},
		{"no evidence", answerOf(map[string]any{"evidence": nil}), MissingField},
		{"empty evidence", answerOf(map[string]any{"evidence": []string{}}), MissingField},
		{"no reason", answerOf(map[string]any{"reason": nil}), MissingField},
		{"blank reason", answerOf(map[string]any{"reason": "  "}), MissingField},
		{"no success signal", answerOf(map[string]any{"success_signal": nil}), MissingField},
		{"no next check", answerOf(map[string]any{"next_check_minutes": nil}), MissingField},
		{"action not a string", answerOf(map[string]any{"action": 3}), InvalidField},
		{"target object", answerOf(map[string]any{"target": map[string]string{"id": "t7"}}), InvalidField},
		{"evidence string", answerOf(map[string]any{"evidence": "session:t7"}), InvalidField},
		{"too many refs", answerOf(map[string]any{"evidence": refs}), InvalidField},
		{"empty ref", answerOf(map[string]any{"evidence": []string{""}}), InvalidField},
		{"long reason", answerOf(map[string]any{"reason": long}), InvalidField},
		{"control characters", answerOf(map[string]any{"success_signal": "ok\x1b[2J"}), InvalidField},
		{"c1 control", answerOf(map[string]any{"reason": "ok\u009b2J"}), InvalidField},
		{"bidi override", answerOf(map[string]any{"reason": "ok \u202eevil"}), InvalidField},
		{"fractional minutes", answerOf(map[string]any{"next_check_minutes": 1.5}), InvalidField},
		{"minutes as text", answerOf(map[string]any{"next_check_minutes": "15"}), InvalidField},
		{"no minutes", answerOf(map[string]any{"next_check_minutes": 0}), InvalidField},
		{"minutes over a week", answerOf(map[string]any{"next_check_minutes": MaxNextCheckMins + 1}), InvalidField},
		{"unknown action", answerOf(map[string]any{"action": "reboot"}), UnknownAction},
		{"command as action", answerOf(map[string]any{"action": "wait; tmux kill-server"}), UnknownAction},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := ParseAnswer(c.text)
			if got := reason(err); got != c.want {
				t.Fatalf("reason %q (%v), want %q", got, err, c.want)
			}
			if !strings.HasPrefix(err.Error(), "rejected: "+string(c.want)) {
				t.Errorf("error %q", err)
			}
		})
	}
}

func TestRejectionReasonIsDeterministic(t *testing.T) {
	text := answerOf(map[string]any{"zcommand": 1, "aextra": 2, "command": "ls", "Run": "ls"})
	for range 20 {
		if _, err := ParseAnswer(text); reason(err) != FreeFormCommand || !strings.Contains(err.Error(), `"Run"`) {
			t.Fatalf("err %v", err)
		}
	}
}

func TestRejectionDetailIsRedactedAndBounded(t *testing.T) {
	_, err := ParseAnswer(answerOf(map[string]any{"action": "ghp_" + strings.Repeat("a", 36) + strings.Repeat("z", 900)}))
	var r *Rejection
	if !errors.As(err, &r) || strings.Contains(r.Detail, "ghp_") || len(r.Detail) > maxNoteText {
		t.Fatalf("detail %q", r.Detail)
	}
}
