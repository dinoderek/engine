package upgrade

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// Both marks say what the upgrade changes: the server's commit before it,
// the target and the titles between them, newest first.
func TestUpgradeTellsTheServerWhatItChanges(t *testing.T) {
	f := newFleet(t)
	f.compare = `{"before":"` + oldSHA + `","total":60,"titles":["Newer\tchange","` + strings.Repeat("é", 201) + `"]}`
	if _, err := f.run(false); err != nil {
		t.Fatal(err)
	}
	want := Changes{Before: oldSHA, After: mainSHA, Titles: []string{"Newer change", strings.Repeat("é", 199) + "…"}, Total: 60}
	if !reflect.DeepEqual(f.told, []Changes{want, want}) {
		t.Errorf("told %+v, want %+v twice", f.told, want)
	}
}

// Titles that cannot be read leave a note, and the upgrade goes on with the
// commits it knows.
func TestUpgradeRunsWhenItsTitlesCannotBeRead(t *testing.T) {
	for name, compare := range map[string]string{"gh fails": "", "no JSON": "<html>"} {
		t.Run(name, func(t *testing.T) {
			f := newFleet(t)
			f.compare = compare
			closed, err := f.run(false)
			if err != nil || !closed {
				t.Fatalf("Run = %v, %v:\n%s", closed, err, f.out.String())
			}
			wantOutput(t, f, "note: the titles of its changes could not be read", "every host is upgraded")
			want := Changes{Before: oldSHA[:12], After: mainSHA}
			if !reflect.DeepEqual(f.told, []Changes{want, want}) {
				t.Errorf("told %+v, want %+v twice", f.told, want)
			}
		})
	}
}

// A run over a server already at its target, or one with no engine to
// read, asks GitHub for no changes.
func TestUpgradeWithNothingToCompareReadsNoTitles(t *testing.T) {
	for rev, before := range map[string]string{mainSHA: mainSHA, "": ""} {
		f := newFleet(t)
		f.compare = `{"total":1,"titles":["Never read"]}`
		f.nodes["box"].rev = rev
		if _, err := f.run(false); err != nil {
			t.Fatal(err)
		}
		for _, c := range f.told {
			if !reflect.DeepEqual(c, Changes{Before: before, After: mainSHA}) {
				t.Errorf("from %q told %+v", rev, c)
			}
		}
		if len(f.told) == 0 || strings.Contains(f.out.String(), "titles") {
			t.Errorf("from %q told %+v:\n%s", rev, f.told, f.out.String())
		}
	}
}

func TestNoMoreTitlesThanTheServerTakes(t *testing.T) {
	f := newFleet(t)
	b, err := json.Marshal(map[string]any{"total": 0, "titles": make([]string, maxTitles+10)})
	if err != nil {
		t.Fatal(err)
	}
	f.compare = string(b)
	if _, err := f.run(false); err != nil {
		t.Fatal(err)
	}
	if c := f.told[0]; len(c.Titles) != maxTitles || c.Total != maxTitles {
		t.Errorf("%d titles of %d", len(c.Titles), c.Total)
	}
}
