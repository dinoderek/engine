package control

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestInitiativePagesReassembleLargeListsAndShow(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, _ := repoPlan(t, s)
	id := newInitiative(t, s, repo.ID).ID
	const count = 1050
	const readings = 256
	storeWrite(t, s, func(tx *Tx) {
		for i := 1; i <= count; i++ {
			name := fmt.Sprintf("%04d", i) + strings.Repeat("<", 196)
			fileName := fmt.Sprintf("%04d", i) + strings.Repeat(">", 1018)
			tx.addInitiativeFile(id, InitiativeFile{Name: fileName, Version: 1, Hash: digest(nil), At: s.now(), By: op.Name})
			tx.putMeasure(id, Measurement{Name: name, Sequence: 1, Value: "1", Unit: strings.Repeat(">", 200), At: s.now(), By: op.Name})
		}
		tx.putMeasure(id, Measurement{Name: "time", Value: "8", Unit: "ms", At: s.now(), By: op.Name})
		for i := 1; i <= readings; i++ {
			tx.putMeasure(id, Measurement{Name: "time", Sequence: i, Value: fmt.Sprint(i), Unit: "ms", Conditions: strings.Repeat("c", 8192), At: s.now(), By: op.Name})
		}
	})
	token := Secret()
	server := httptest.NewServer(Handler(s, token, t.Logf))
	t.Cleanup(server.Close)
	client := Client{URL: server.URL, Token: token}
	read := func(op, name string) Response {
		t.Helper()
		out, err := client.Call(t.Context(), Request{Op: op, ID: id, Body: name})
		if err != nil || out.RecordNext != nil {
			t.Fatalf("%s: %v, cursor %v", op, err, out.RecordNext)
		}
		return out
	}
	files := read(OpFileList, "").Files
	if len(files) != count {
		t.Fatal(len(files))
	}
	for i, f := range files {
		if !strings.HasPrefix(f.Name, fmt.Sprintf("%04d", i+1)) {
			t.Fatal("file order", i)
		}
	}
	for _, name := range []string{"", "time"} {
		all := read(OpMeasureList, name).Measurements
		want := readings + 1
		if name == "" {
			want += count
		}
		if len(all) != want {
			t.Fatal(len(all))
		}
		for i, m := range all[len(all)-readings-1:] {
			if m.Sequence != i || m.Name != "time" {
				t.Fatal("reading order", i)
			}
		}
	}
	view := read(OpInitiative, "").Initiative
	if view.Item.ID != id || view.Item.Body != "The goal" || len(view.Briefs) != 1 || len(view.Measures) != count+1 || view.Measures[count].Now != "256" {
		t.Fatal("incomplete show")
	}
}

func TestInitiativeCursorMustAdvance(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"record_next":{"name":"x","sequence":1}}`)
	}))
	t.Cleanup(server.Close)
	c := Client{URL: server.URL}
	if _, err := c.Call(t.Context(), Request{Op: OpFileList, ID: "n1"}); err == nil || !strings.Contains(err.Error(), "non-advancing") {
		t.Fatal(err)
	}
}
