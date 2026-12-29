package controlrun

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/recovery"
)

const policyFile = `default_harness = "claude"
gb_per_session = 8
reserve_gb = 0

[harness.claude]
max_sessions = 2
launch = "{bin} --model {model}"
tiers.deep     = { model = "reviewer", effort = "high" }
tiers.standard = { model = "executor", effort = "high" }
tiers.light    = { model = "executor", effort = "low" }

[host.devbox]
address = "me@devbox"
harnesses = ["claude"]
ram_gb = 16
max_sessions = 2
bin = { claude = "~/bin/claude" }
`

// withPolicy is the coordinator's config with the policy a hosts.toml
// carrying table states, as a read of that file would give it.
func withPolicy(t *testing.T, c *Coordinator, base *hosts.Config, table string) {
	t.Helper()
	read, err := hosts.Parse(policyFile + "\n" + table)
	if err != nil {
		t.Fatal(err)
	}
	cfg := *base
	cfg.Recovery, cfg.RecoveryErr = read.Recovery, read.RecoveryErr
	c.Config = &cfg
}

// policyNotices are the operator notices about the [recovery] table.
func policyNotices(c *Coordinator) []string {
	st, _ := snapshotOf(c.Service.Store)
	var out []string
	for _, u := range st.Updates {
		if u.Item == "" && u.Recipient == "operator" && strings.Contains(u.Lead, "[recovery] table") {
			out = append(out, u.Body)
		}
	}
	return out
}

// ticking moves the coordinator's clock a minute on every read.
func ticking(c *Coordinator) {
	at := time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC)
	c.Service.Now = func() time.Time { at = at.Add(time.Minute); return at }
}

func TestInvalidPolicyKeepsTheLastGoodAndAlertsOncePerError(t *testing.T) {
	t.Parallel()
	c, h, _, _, _ := setup(t)
	ticking(c)
	base := c.Config
	withPolicy(t, c, base, "[recovery]\nmode = \"advise\"\n")
	pass(t, c)
	good := c.RecoveryPolicy()
	if good.Mode != recovery.Advise || len(policyNotices(c)) != 0 {
		t.Fatalf("valid policy: %+v, notices %v", good, policyNotices(c))
	}

	withPolicy(t, c, base, "[recovery]\nmode = \"manual\"\n")
	pass(t, c)
	pass(t, c)
	notes := policyNotices(c)
	if c.RecoveryPolicy().Revision != good.Revision || len(notes) != 1 {
		t.Fatalf("an invalid table keeps the last good policy and alerts once: %+v, %v", c.RecoveryPolicy(), notes)
	}
	if !strings.Contains(notes[0], "keeps its last good recovery policy, revision "+good.Revision) || !strings.Contains(notes[0], `unknown mode "manual"`) {
		t.Errorf("notice: %s", notes[0])
	}
	if len(h.launches) != 1 {
		t.Errorf("coordination stopped: launches %v", h.launches)
	}

	withPolicy(t, c, base, "[recovery]\nmode = \"auto\"\nretries = 1\n")
	pass(t, c)
	if notes = policyNotices(c); len(notes) != 2 || !strings.Contains(notes[1], "unknown key retries") {
		t.Fatalf("a distinct error alerts: %v", notes)
	}

	withPolicy(t, c, base, "[recovery]\nmode = \"advise\"\n")
	pass(t, c)
	withPolicy(t, c, base, "[recovery]\nmode = \"manual\"\n")
	pass(t, c)
	if notes = policyNotices(c); len(notes) != 3 || c.RecoveryPolicy().Revision != good.Revision {
		t.Fatalf("fixing then breaking again alerts again: %v", notes)
	}

	withPolicy(t, c, base, "[recovery]\nmode = \"auto\"\n")
	pass(t, c)
	if c.RecoveryPolicy().Mode != recovery.Auto {
		t.Errorf("a valid table replaces the policy: %+v", c.RecoveryPolicy())
	}
}

func TestInvalidPolicyAtFirstLoadIsLegacy(t *testing.T) {
	t.Parallel()
	c, h, _, _, _ := setup(t)
	if c.RecoveryPolicy().Revision != recovery.Off().Revision {
		t.Fatal("before a read, the policy is off")
	}
	withPolicy(t, c, c.Config, "[recovery]\nmode = \"auto\"\nmax_concurrent = 0\n")
	pass(t, c)
	pass(t, c)
	p := c.RecoveryPolicy()
	if p.Revision != recovery.Off().Revision || p.Class(recovery.Merge).Mode != recovery.Legacy {
		t.Errorf("policy: %+v", p)
	}
	notes := policyNotices(c)
	if len(notes) != 1 || !strings.Contains(notes[0], "stays legacy") || !strings.Contains(notes[0], "max_concurrent must be from 1 to 16") {
		t.Errorf("notices: %v", notes)
	}
	if len(h.launches) != 1 {
		t.Errorf("coordination stopped: launches %v", h.launches)
	}
}

// A hosts.toml broken outside [recovery] coordinates nothing, as before, and
// leaves the policy alone.
func TestBrokenFileElsewhereKeepsTodaysBehaviour(t *testing.T) {
	t.Parallel()
	c, h, _, plan, _ := setup(t)
	withPolicy(t, c, c.Config, "[recovery]\nmode = \"advise\"\n")
	pass(t, c)
	good := c.RecoveryPolicy()

	home := t.TempDir()
	dir := hosts.ConfigDir(home)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	broken := strings.Replace(policyFile, "gb_per_session = 8", "gb_per_session = 0", 1) + "\n[recovery]\nmode = \"auto\"\n"
	for name, text := range map[string]string{"hosts.toml": broken, "host": "devbox\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	c.Config, c.Home = nil, home
	launched := len(h.launches)
	pass(t, c)
	if c.RecoveryPolicy().Revision != good.Revision || len(policyNotices(c)) != 0 {
		t.Errorf("policy %+v, notices %v", c.RecoveryPolicy(), policyNotices(c))
	}
	st, _ := snapshotOf(c.Service.Store)
	read := 0
	for _, u := range st.Updates {
		if u.Item == plan.ID && strings.Contains(u.Lead, "could not be read, so nothing is coordinated") && strings.Contains(u.Body, "gb_per_session must be at least 1") {
			read++
		}
	}
	if read != 1 || len(h.launches) != launched {
		t.Errorf("configuration notices %d, launches %d, was %d", read, len(h.launches), launched)
	}
	if err := c.Service.Store.Read(t.Context(), func(tx *control.Tx) error {
		alerts := control.Alerts(control.StuckItems(tx, c.Service.Now()))
		if !slices.ContainsFunc(alerts, func(a control.Alert) bool { return a.ID == "cause/configuration" }) {
			t.Errorf("no alert on the one cause: %+v", alerts)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if got := stuckNow(t, c); len(got) != 1 || got[0].ID != plan.ID+"/blocked" || !strings.Contains(got[0].Text, "gb_per_session must be at least 1") {
		t.Errorf("stuck %+v, want the plan, on its configuration", got)
	}
}

// The diagnose op accepts every diagnosis_seconds the policy allows, and no
// more.
func TestDiagnosisTimeoutCeilingMatchesThePolicy(t *testing.T) {
	t.Parallel()
	for _, b := range recovery.Bounds {
		if b.Key == recovery.DiagnosisSeconds && b.Max != hostops.MaxDiagnosisSeconds {
			t.Errorf("diagnosis_seconds ceiling %d, the diagnose op's %d", b.Max, hostops.MaxDiagnosisSeconds)
		}
		if b.Key == recovery.DiagnosisSeconds && DiagnosisLimit <= time.Duration(b.Max)*time.Second+diagnosisGrace {
			t.Errorf("a diagnose call's limit %s does not outlast diagnosis_seconds %d and its grace", DiagnosisLimit, b.Max)
		}
	}
}
