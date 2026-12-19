package reconcile

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/recovery"
)

// decisionText is a restart of t7 with changes, as a diagnostician answers.
func decisionText(changes map[string]any) string {
	f := map[string]any{"action": "restart", "target": "item:t7", "probe": "", "evidence": []string{"session:t7", "update:4"},
		"reason": "no activity for an hour", "success_signal": "a new turn", "next_check_minutes": 20}
	for k, v := range changes {
		f[k] = v
	}
	data, _ := json.Marshal(f)
	return string(data)
}

func rejection(err error) recovery.RejectReason {
	var r *recovery.Rejection
	if errors.As(err, &r) {
		return r.Reason
	}
	return ""
}

// stalledEvidence is t7's quiet incident's bundle under p.
func stalledEvidence(p recovery.Policy) (View, recovery.Bundle) {
	v := stalled()
	return v, v.Evidence(quietIncident(), p, EvidenceInput{Updates: []control.Update{{ID: 4, Item: "t7", Kind: "claim"}}})
}

func TestValidDecisionTakesItsArgumentsFromTheRecords(t *testing.T) {
	v, b := stalledEvidence(autoPolicy())
	d, err := v.CheckDecision(quietIncident(), autoPolicy(), b, decisionText(nil))
	if err != nil {
		t.Fatal(err)
	}
	want := Decision{Incident: "i1", Class: recovery.Session, Mode: recovery.Auto, Action: recovery.Restart,
		Target: recovery.NewTarget(recovery.ItemTarget, "t7"), Item: "t7", Attempt: "a7", Run: "run-7", Host: "devbox",
		Evidence: []string{"session:t7", "update:4"}, Reason: "no activity for an hour", Success: "a new turn",
		NextCheck: t0.Add(20 * time.Minute)}
	if d.Incident != want.Incident || d.Mode != want.Mode || d.Action != want.Action || d.Target != want.Target || d.Item != want.Item ||
		d.Attempt != want.Attempt || d.Run != want.Run || d.Host != want.Host || !slices.Equal(d.Evidence, want.Evidence) ||
		d.Reason != want.Reason || d.Success != want.Success || !d.NextCheck.Equal(want.NextCheck) || d.Class != want.Class {
		t.Fatalf("got %+v\nwant %+v", d, want)
	}
	a := d.Recorded("x2", "r2")
	if a.Key != "x2" || a.Round != "r2" || a.Action != "restart" || a.Target != "t7" || a.Mode != "auto" ||
		!a.NextCheck.Equal(want.NextCheck) || a.Success != "a new turn" || len(a.Evidence) != 2 {
		t.Fatalf("recorded %+v", a)
	}
}

func TestDecisionTextIsRedacted(t *testing.T) {
	v, b := stalledEvidence(autoPolicy())
	secret := "ghp_" + strings.Repeat("Q", 36)
	d, err := v.CheckDecision(quietIncident(), autoPolicy(), b, decisionText(map[string]any{"reason": "token " + secret, "success_signal": "push with " + secret}))
	if err != nil || strings.Contains(d.Reason+d.Success, secret) {
		t.Fatalf("decision %+v, err %v", d, err)
	}
}

func TestRedactedTextStillFitsTheIncident(t *testing.T) {
	v, b := stalledEvidence(autoPolicy())
	long := strings.Repeat("auth:x ", 142)
	d, err := v.CheckDecision(quietIncident(), autoPolicy(), b, decisionText(map[string]any{"reason": long, "success_signal": long}))
	if err != nil || len(d.Reason) > recovery.MaxAnswerText || len(d.Success) > recovery.MaxAnswerText || strings.Contains(d.Reason, "auth:x") {
		t.Fatalf("reason %d bytes, success %d bytes, err %v", len(d.Reason), len(d.Success), err)
	}
}

func TestModeIsTheNarrowerOfTheBundlesAndNow(t *testing.T) {
	advise := recovery.Effective(recovery.Settings{Mode: recovery.Advise})
	v, b := stalledEvidence(advise)
	d, err := v.CheckDecision(quietIncident(), autoPolicy(), b, decisionText(nil))
	if err != nil || d.Mode != recovery.Advise {
		t.Fatalf("mode %s, err %v", d.Mode, err)
	}
}

func TestHostDecisionAndAdviseMode(t *testing.T) {
	advise := recovery.Effective(recovery.Settings{Mode: recovery.Auto, Classes: map[recovery.Class]recovery.Stated{recovery.Session: {Mode: recovery.Advise}}})
	v, b := stalledEvidence(advise)
	d, err := v.CheckDecision(quietIncident(), advise, b, decisionText(map[string]any{"action": "wait", "target": "host:devbox", "evidence": []string{"host:devbox"}}))
	if err != nil {
		t.Fatal(err)
	}
	if d.Host != "devbox" || d.Item != "" || d.Attempt != "" || d.Mode != recovery.Advise || d.Recorded("x", "").Mode != control.ModeAdvise {
		t.Fatalf("decision %+v", d)
	}
}

func TestCheckDecisionRejections(t *testing.T) {
	narrowed := recovery.Effective(recovery.Settings{Mode: recovery.Auto, Actions: recovery.Allowlist{Set: true, Actions: []recovery.Action{recovery.Wait}}})
	cases := []struct {
		name   string
		change func(v *View, inc *control.Incident, p *recovery.Policy) string
		want   recovery.RejectReason
	}{
		{"closed incident", func(_ *View, inc *control.Incident, _ *recovery.Policy) string {
			inc.State = control.IncidentClosed
			return decisionText(nil)
		}, recovery.StaleEvidence},
		{"evidence of another incident", func(_ *View, inc *control.Incident, _ *recovery.Policy) string {
			inc.ID = "i9"
			return decisionText(nil)
		}, recovery.StaleEvidence},
		{"evidence of another class", func(_ *View, inc *control.Incident, _ *recovery.Policy) string {
			inc.Class = "death"
			return decisionText(nil)
		}, recovery.StaleEvidence},
		{"item moved on", func(v *View, _ *control.Incident, _ *recovery.Policy) string {
			v.Tasks[1].Version++
			return decisionText(nil)
		}, recovery.StaleEvidence},
		{"new attempt", func(v *View, _ *control.Incident, _ *recovery.Policy) string {
			v.Tasks[1].Current.ID = "a8"
			return decisionText(nil)
		}, recovery.StaleEvidence},
		{"new run", func(v *View, _ *control.Incident, _ *recovery.Policy) string {
			v.Tasks[1].Current.RunID = "run-8"
			return decisionText(nil)
		}, recovery.StaleEvidence},
		{"item gone", func(v *View, _ *control.Incident, _ *recovery.Policy) string {
			v.Tasks = v.Tasks[:1]
			return decisionText(nil)
		}, recovery.UnknownTarget},
		{"host left hosts.toml", func(v *View, _ *control.Incident, _ *recovery.Policy) string {
			v.Fleet.Hosts = nil
			return decisionText(map[string]any{"action": "wait", "target": "host:devbox"})
		}, recovery.UnknownTarget},
		{"policy narrowed mid-flight", func(_ *View, _ *control.Incident, p *recovery.Policy) string {
			*p = narrowed
			return decisionText(nil)
		}, recovery.NotPermitted},
		{"invented target", func(*View, *control.Incident, *recovery.Policy) string {
			return decisionText(map[string]any{"target": "item:t6"})
		}, recovery.UnknownTarget},
		{"not json", func(*View, *control.Incident, *recovery.Policy) string { return "restart t7" }, recovery.NotJSON},
		{"next check too late", func(*View, *control.Incident, *recovery.Policy) string {
			return decisionText(map[string]any{"next_check_minutes": 45})
		}, recovery.TooLate},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			v, b := stalledEvidence(autoPolicy())
			inc, p := quietIncident(), autoPolicy()
			text := c.change(&v, &inc, &p)
			if _, err := v.CheckDecision(inc, p, b, text); rejection(err) != c.want {
				t.Fatalf("err %v, want %s", err, c.want)
			}
		})
	}
}

func TestNextCheckMayWaitForAnAuthoritativeReset(t *testing.T) {
	v := stalled()
	v.Tasks[1].Session.ResetsAt = t0.Add(3 * time.Hour).Unix()
	inc := quietIncident()
	inc.Class = "limit"
	b := v.Evidence(inc, autoPolicy(), EvidenceInput{Updates: []control.Update{{ID: 4}}})
	d, err := v.CheckDecision(inc, autoPolicy(), b, decisionText(map[string]any{"action": "wait", "next_check_minutes": 180, "evidence": []string{"reset:t7"}}))
	if err != nil || !d.NextCheck.Equal(t0.Add(3*time.Hour)) {
		t.Fatalf("decision %+v, err %v", d, err)
	}
	if _, err := v.CheckDecision(inc, autoPolicy(), b, decisionText(map[string]any{"action": "wait", "next_check_minutes": 181})); rejection(err) != recovery.TooLate {
		t.Fatalf("err %v", err)
	}
}

func TestBundleBuiltWhileLegacyDecidesNothing(t *testing.T) {
	v, b := stalledEvidence(recovery.Effective(recovery.Settings{Mode: recovery.Legacy}))
	if _, err := v.CheckDecision(quietIncident(), autoPolicy(), b, decisionText(nil)); rejection(err) != recovery.NotPermitted {
		t.Fatalf("err %v", err)
	}
}
