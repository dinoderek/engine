package controlcmd

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hosts"
)

// engine serve --upgrade-hold writes the run's hold for each host into the
// stopped server's store, and refuses a run with no hosts or with a backup.
func TestServeWritesAnUpgradeHoldOffline(t *testing.T) {
	t.Parallel()
	e, _ := environment(t)
	tokenPath := filepath.Join(hosts.ConfigDir(e.Home), ServerTokenFile)
	if err := os.MkdirAll(filepath.Dir(tokenPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tokenPath, []byte(control.Secret()+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(t.TempDir(), "control.db")
	commit := strings.Repeat("2", 40)
	if code := Main([]string{"serve", "--db", db, "--upgrade-hold", "run-a", "--commit", commit, "--hosts", "box,lab"}, e); code != 0 {
		t.Fatalf("exit %d: %s", code, e.Err)
	}
	store, err := control.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	var recs map[string]control.HostRecord
	err = store.Read(context.Background(), func(tx *control.Tx) error { recs = tx.HostRecords(); return nil })
	_ = store.Close()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"box", "lab"} {
		if h := recs[name].Upgrade; h == nil || h.Run != "run-a" || h.Commit != commit || recs[name].ReadyGen != 1 {
			t.Errorf("%s: %+v", name, recs[name])
		}
	}
	for _, c := range []struct {
		args []string
		code int
		want string
	}{
		{[]string{"--upgrade-hold", "run-a", "--commit", commit}, 2, "name the held hosts with --hosts"},
		{[]string{"--upgrade-hold", "run-a", "--commit", commit, "--hosts", "box,"}, 2, "name the held hosts with --hosts"},
		{[]string{"--upgrade-hold", "run-a", "--hosts", "box"}, 1, "names its run, its commit and the hosts"},
		{[]string{"--upgrade-hold", "run-a", "--backup", filepath.Join(t.TempDir(), "b.db")}, 2, "--backup and --upgrade-hold are separate runs"},
	} {
		errOut := &bytes.Buffer{}
		e.Err = errOut
		if code := Main(append([]string{"serve", "--db", db}, c.args...), e); code != c.code || !strings.Contains(errOut.String(), c.want) {
			t.Errorf("%q: exit %d, %s; want %d and %q", c.args, code, errOut, c.code, c.want)
		}
	}
}

func TestRenderHostStatusNamesAnUpgradeHold(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	held := control.HostStatus{At: fleetAt, Hosts: []control.HostRow{{Name: "lab", Slots: 1, FreeSlots: 1, Paused: true, PausedBy: control.PausedByOperator,
		Upgrade: &control.UpgradeHold{Run: "run-a"}, Readiness: []control.HostReadiness{{Repo: "o/a", State: "unknown"}}}}}
	if err := renderHostStatus(&out, held, fleetAt); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); !strings.Contains(got, "lab (paused) (held until engine upgrade's setup of it passes)") || !strings.Contains(got, "1 repo(s) not probed yet") {
		t.Errorf("host status:\n%s", got)
	}
}
