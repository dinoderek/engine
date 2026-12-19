package hosts

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/recovery"
)

// policyExample is the [recovery] example in docs/recovery-policy.md.
func policyExample(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile("../../docs/recovery-policy.md")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile("(?s)```toml\n(.*?)```").FindSubmatch(data)
	if m == nil {
		t.Fatal("no toml block in docs/recovery-policy.md")
	}
	return string(m[1])
}

func TestRecoveryDocExample(t *testing.T) {
	c, err := Parse(base + "\n" + policyExample(t))
	if err != nil || c.RecoveryErr != nil {
		t.Fatal(err, c.RecoveryErr)
	}
	p := c.Recovery
	if p.Mode != recovery.Auto || p.Limit(recovery.MaxConcurrent) != 1 || p.Limit(recovery.MaxWaitMinutes) != 30 {
		t.Errorf("global: %+v", p)
	}
	if got := p.Class(recovery.Host); got.Mode != recovery.Advise {
		t.Errorf("host: %+v", got)
	}
	if got := p.Class(recovery.Session); got.Mode != recovery.Auto || !slices.Equal(got.Actions, []recovery.Action{recovery.Wait, recovery.Wake, recovery.Restart, recovery.Escalate}) {
		t.Errorf("session: %+v", got)
	}
}

func TestRecoveryEveryKey(t *testing.T) {
	c, err := Parse(base + `
[recovery]
mode = "advise"
max_concurrent = 2
diagnosis_seconds = 60
max_diagnoses = 4
max_interventions = 0
max_wait_minutes = 15
actions = ["wait", "probe", "wake", "escalate"]

[recovery.merge]
mode = "legacy"
actions = ["probe", "wake"]

[recovery.cleanup]
actions = []
`)
	if err != nil || c.RecoveryErr != nil {
		t.Fatal(err, c.RecoveryErr)
	}
	want := recovery.Effective(recovery.Settings{
		Mode:    recovery.Advise,
		Limits:  map[string]int{"max_concurrent": 2, "diagnosis_seconds": 60, "max_diagnoses": 4, "max_interventions": 0, "max_wait_minutes": 15},
		Actions: recovery.Allowlist{Set: true, Actions: []recovery.Action{"wait", "probe", "wake", "escalate"}},
		Classes: map[recovery.Class]recovery.Stated{
			recovery.Merge:   {Mode: recovery.Legacy, Actions: recovery.Allowlist{Set: true, Actions: []recovery.Action{"probe", "wake"}}},
			recovery.Cleanup: {Actions: recovery.Allowlist{Set: true}},
		},
	})
	if c.Recovery.Revision != want.Revision {
		t.Errorf("policy %+v\nwant %+v", c.Recovery, want)
	}
	if got := c.Recovery.Class(recovery.Merge); got.Mode != recovery.Legacy || !slices.Equal(got.Actions, []recovery.Action{"probe", "wake", "escalate"}) {
		t.Errorf("merge: %+v", got)
	}
	if got := c.Recovery.Class(recovery.Cleanup).Actions; !slices.Equal(got, []recovery.Action{recovery.Escalate}) {
		t.Errorf("cleanup: %v", got)
	}
}

// An omitted table, or one naming no mode, is full autonomy for every
// class with the default bounds; mode = "legacy" still restores the
// deterministic rules everywhere.
func TestRecoveryOmittedTableIsAutoAndLegacyStillParses(t *testing.T) {
	c, err := Parse(base)
	if err != nil || c.RecoveryErr != nil {
		t.Fatal(err, c.RecoveryErr)
	}
	if c.Recovery.Revision != recovery.Default().Revision || c.Recovery.Limit(recovery.MaxDiagnoses) != 3 || c.Recovery.Limit(recovery.MaxInterventions) != 2 {
		t.Errorf("policy: %+v", c.Recovery)
	}
	for _, class := range recovery.Classes {
		if got := c.Recovery.Class(class); got.Mode != recovery.Auto || !slices.Equal(got.Actions, recovery.Supported(class)) {
			t.Errorf("omitted table: %s is %+v", class, got)
		}
	}
	c, _ = Parse(base + "\n[recovery]\nmax_concurrent = 1\n")
	if c.RecoveryErr != nil || c.Recovery.Mode != recovery.Auto || c.Recovery.Revision != recovery.Default().Revision {
		t.Errorf("a table without mode: %+v, %v", c.Recovery, c.RecoveryErr)
	}
	c, _ = Parse(base + "\n[recovery]\nmode = \"legacy\"\n")
	if c.RecoveryErr != nil || c.Recovery.Revision != recovery.Off().Revision {
		t.Errorf("legacy: %+v, %v", c.Recovery, c.RecoveryErr)
	}
	for _, class := range recovery.Classes {
		if got := c.Recovery.Class(class).Mode; got != recovery.Legacy {
			t.Errorf("legacy: %s is %s", class, got)
		}
	}
}

func TestRecoveryEquivalentFilesShareARevision(t *testing.T) {
	a, _ := Parse(base + "\n[recovery]\nmode = \"advise\"\n[recovery.host]\nmode = \"auto\"\n")
	b, _ := Parse(base + "\n[recovery]\nmode = \"advise\"\nmax_diagnoses = 3\n[recovery.host]\nactions = [\"probe\", \"wait\", \"pause\", \"evacuate\", \"unpause\"]\n")
	other, _ := Parse(base + "\n[recovery]\nmode = \"advise\"\nmax_diagnoses = 2\n")
	if a.RecoveryErr != nil || b.RecoveryErr != nil || other.RecoveryErr != nil {
		t.Fatal(a.RecoveryErr, b.RecoveryErr, other.RecoveryErr)
	}
	if a.Recovery.Revision != b.Recovery.Revision {
		t.Errorf("equivalent files: %s and %s", a.Recovery.Revision, b.Recovery.Revision)
	}
	if other.Recovery.Revision == a.Recovery.Revision {
		t.Error("a different effective policy shares the revision")
	}
}

// A [recovery] violation is the policy's alone: the rest of the file loads,
// the policy is Off, and the error names its table and key like any other.
func TestRecoveryViolations(t *testing.T) {
	cases := []struct{ name, table, want string }{
		{"unknown key", "[recovery]\nmode = \"auto\"\nretries = 3\n", "recovery: unknown key retries"},
		{"unknown class", "[recovery]\n[recovery.network]\nmode = \"auto\"\n", `recovery: unknown class "network"; known: merge, session, death, dispatch, limit, host, cleanup, server`},
		{"unknown class key", "[recovery.session]\nmax_concurrent = 2\n", "recovery.session: unknown key max_concurrent"},
		{"unknown mode", "[recovery]\nmode = \"manual\"\n", `recovery: unknown mode "manual"; known: legacy, advise, auto`},
		{"unknown class mode", "[recovery.death]\nmode = \"yes\"\n", `recovery.death: unknown mode "yes"`},
		{"empty mode", "[recovery]\nmode = \"\"\n", "recovery: mode must not be empty"},
		{"unknown action", "[recovery]\nactions = [\"wait\", \"reboot\"]\n", `recovery: unknown action "reboot"`},
		{"unsupported class action", "[recovery.server]\nactions = [\"evacuate\"]\n", `recovery.server: action "evacuate" is not one class server supports: wait, probe, start-service, escalate`},
		{"action twice", "[recovery.limit]\nactions = [\"wait\", \"wait\"]\n", `recovery.limit: actions lists "wait" twice`},
		{"actions not a list", "[recovery]\nactions = \"wait\"\n", "recovery: actions must be an array of strings"},
		{"bound too low", "[recovery]\nmax_concurrent = 0\n", "recovery: max_concurrent must be from 1 to 16"},
		{"bound too high", "[recovery]\ndiagnosis_seconds = 3600\n", "recovery: diagnosis_seconds must be from 10 to 1800"},
		{"negative bound", "[recovery]\nmax_interventions = -1\n", "recovery: max_interventions must be from 0 to 10"},
		{"bound not an integer", "[recovery]\nmax_wait_minutes = \"30\"\n", "recovery: max_wait_minutes must be an integer"},
		{"class not a table", "[recovery]\nhost = \"advise\"\n", "recovery: unknown key host"},
		{"mode as a table", "[recovery.mode]\nx = 1\n", "recovery: mode must be a string"},
		{"recovery not a table", "recovery = \"auto\"\n", "top level: recovery must be a table"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			src := base + "\n" + c.table
			if strings.HasPrefix(c.table, "recovery =") {
				src = c.table + base
			}
			cfg, err := Parse(src)
			if err != nil {
				t.Fatalf("the rest of the file failed: %v", err)
			}
			if cfg.RecoveryErr == nil || !strings.Contains(cfg.RecoveryErr.Error(), c.want) {
				t.Errorf("got %v\nwant %q", cfg.RecoveryErr, c.want)
			}
			if cfg.Recovery.Revision != recovery.Off().Revision || cfg.Hosts["mac"].Name != "mac" {
				t.Errorf("policy %+v, hosts %v", cfg.Recovery, cfg.HostNames())
			}
		})
	}
}

func TestRecoveryFirstViolationWins(t *testing.T) {
	cfg, _ := Parse(base + "\n[recovery]\nmax_concurrent = 0\nmode = \"bad\"\n[recovery.bogus]\n")
	if cfg.RecoveryErr == nil || !strings.Contains(cfg.RecoveryErr.Msg, "max_concurrent") {
		t.Errorf("got %v", cfg.RecoveryErr)
	}
}

// A broken file elsewhere fails as before, whatever the [recovery] table says.
func TestRecoveryDoesNotMaskTheFile(t *testing.T) {
	src := strings.Replace(base, "gb_per_session = 8", "gb_per_session = 0", 1) + "\n[recovery]\nmode = \"auto\"\n"
	if _, err := Parse(src); err == nil || !strings.Contains(err.Error(), "gb_per_session must be at least 1") {
		t.Errorf("got %v", err)
	}
	if _, err := Parse(src + "bogus = 1\n"); err == nil || strings.Contains(err.Error(), "recovery") {
		t.Errorf("a recovery error never replaces the file's: %v", err)
	}
}
