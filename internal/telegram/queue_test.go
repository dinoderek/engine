package telegram

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/queueview"
)

func TestQueueReadsTheFleetOnEachTap(t *testing.T) {
	t.Parallel()
	r := newDigestRig(t)
	r.l.Service.StatusPass = func() control.StatusPass {
		at := r.now.Add(-time.Hour)
		return control.StatusPass{
			Fleet: control.HostStatus{At: at, Hosts: []control.HostRow{
				{Name: "mac", Unready: "waiting for <b>tools</b> & \"keys\""},
				{Name: "devbox", Unreachable: "offline"},
			}},
			Seen: map[string]control.HostSeen{"mac": {At: at, Capacity: control.HostCapacity{Slots: 3, Running: 1, Lent: 1, Free: 1, Parked: 2}}},
		}
	}
	r.ask(message(1, 99, "/status"))
	sent := r.f.told(t, "sendMessage")
	if !strings.Contains(sent[0].text, "Queue · stale") || !strings.Contains(sent[0].keys, "r:q:1") {
		t.Fatalf("status %+v", sent)
	}
	r.f.unparsed = 1
	tap := reportTap("queue", 99, 11, "r:q:1")
	if !r.ask(tap) || r.ask(tap) {
		t.Fatal("queue tap did not run exactly once")
	}
	q := command(t, r.l.Service, control.Request{Op: control.OpFleetQueue}).FleetQueue
	want := strings.TrimSpace(queueview.Text(*q, r.now.Location()))
	edits := r.f.told(t, "editMessageText")
	if len(edits) != 2 || edits[0].text != want || r.f.calls["editMessageText"][1]["text"] != want || !strings.Contains(want, "STALE") ||
		!strings.Contains(want, "slots unknown") || !strings.Contains(want, "2 parked") {
		t.Fatalf("queue edits %+v", edits)
	}
	if raw := r.f.calls["editMessageText"][0]["text"].(string); !strings.Contains(raw, "&lt;b&gt;tools&lt;/b&gt; &amp;") {
		t.Errorf("HTML %s", raw)
	}
	r.l.Service.StatusPass = func() control.StatusPass { return control.StatusPass{Idle: true} }
	r.ask(reportTap("refresh", 99, 11, "r:q:1"))
	last := r.f.told(t, "editMessageText")[2]
	if !strings.Contains(last.text, "nothing is coordinated") || strings.Contains(last.text, "MAC") || strings.Count(last.text, "None") != 2 {
		t.Errorf("refresh %+v", last)
	}
}

func TestQueueNavigationPreservesPinnedStatusAndDecisions(t *testing.T) {
	t.Parallel()
	r, _ := newPinnedRig(t)
	r.set("notifications", control.NotifyActions)
	r.decide("Keep this?", "yes", "revert")
	r.pinned("first", 0, calls{1, 0, 1, 0})
	r.ask(reportTap("pin", 99, 11, "r:q:new"))
	r.ask(reportTap("progress", 99, 12, "r:p:1440"))
	sent := r.f.told(t, "sendMessage")
	edits := r.f.told(t, "editMessageText")
	if len(sent) != 2 || !strings.Contains(sent[1].text, "Queue ·") || len(edits) != 1 || edits[0].message != 12 ||
		!strings.Contains(edits[0].text, "Keep this?") || !strings.HasPrefix(edits[0].keys, "r:n:1440") {
		t.Fatalf("sent %+v, edits %+v", sent, edits)
	}
	r.ask(reportTap("old", 99, 12, "r:n:720"))
	if r.f.count("editMessageText") != 1 || !strings.Contains(r.f.told(t, "sendMessage")[2].text, "Last 12 h") {
		t.Fatal("a decision-bearing report was overwritten")
	}
}

func TestQueuePagesKeepWorkAndReasonsTogether(t *testing.T) {
	t.Parallel()
	q := control.FleetQueue{At: time.Date(2026, 12, 24, 19, 15, 0, 0, time.UTC), Pass: control.QueuePass{State: control.QueueUnread}}
	for i := range 20 {
		ref := control.QueueRef{Name: fmt.Sprintf("demo-%02d", i), Host: "mac", Repo: "o/one"}
		q.Turns = append(q.Turns, control.QueueTurn{QueueRef: ref, Place: i, State: control.TurnWaiting, Why: strings.Repeat("🧪&", 115)})
		q.Blocked = append(q.Blocked, control.QueueBlocked{QueueRef: ref, Causes: []control.QueueCause{
			{Text: strings.Repeat("🧪<", 115), Next: fmt.Sprintf("engine answer %d", i)},
		}})
	}
	q.Hosts = []control.QueueHost{{Name: "mac", State: control.QueueUnread}}
	var all string
	for n := 1; ; n++ {
		out := queueAnswer(q, time.UTC, n)
		page := plain(out.text)
		if units(page) > MessageLimit || strings.Contains(page, "Read the full row") {
			t.Fatalf("page %d: %s", n, page)
		}
		if strings.Contains(page, "Turn ") && (!strings.Contains(page, "MAC") || !strings.Contains(page, "o/one")) {
			t.Errorf("lost group on page %d", n)
		}
		all += page + "\n"
		if len(out.keys.Rows[1]) == 1 && out.keys.Rows[1][0].Text == "Previous" {
			if queueAnswer(q, time.UTC, 100).text != out.text {
				t.Error("old page did not clamp to the last")
			}
			break
		}
	}
	for i, b := range queueview.Blocks(q, time.UTC) {
		_, rest, ok := strings.Cut(all, strings.TrimSpace(b.Text))
		if !ok {
			t.Fatalf("block %d is split, lost or out of order", i)
		}
		all = rest
	}
}

// Telegram shows the rows of the command's fixture, in the command's order.
func TestQueueShowsWhatTheCommandShows(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("../queueview/testdata/queue.json")
	if err != nil {
		t.Fatal(err)
	}
	const pr = 48 // the files call it N
	var q control.FleetQueue
	if err := json.Unmarshal(bytes.ReplaceAll(raw, []byte("/pull/N"), fmt.Appendf(nil, "/pull/%d", pr)), &q); err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile("../queueview/testdata/queue.golden")
	if err != nil {
		t.Fatal(err)
	}
	got := strings.ReplaceAll(plain(queueAnswer(q, time.UTC, 1).text), fmt.Sprintf("PR %d", pr), "PR N")
	if got != strings.TrimSpace(string(want)) {
		t.Errorf("got\n%s", got)
	}
}

func TestAQueueThatCannotBeReadIsNotEmpty(t *testing.T) {
	t.Parallel()
	r := newDigestRig(t)
	if err := r.l.Service.Store.Close(); err != nil {
		t.Fatal(err)
	}
	if got := r.l.queueLine(); got != "Queue · unavailable" {
		t.Errorf("status says %q", got)
	}
	if err := r.l.answerReport(t.Context(), reportAsk{kind: askQueue, page: 1}, r.now); err == nil {
		t.Error("the failed read was not reported")
	}
	if sent := r.f.told(t, "sendMessage"); len(sent) != 1 || sent[0].text != "The report could not be read. Try again." {
		t.Errorf("sent %+v", sent)
	}
}

func TestQueueOversizedRowAndSummary(t *testing.T) {
	t.Parallel()
	q := control.FleetQueue{Turns: []control.QueueTurn{{Place: 0}, {Place: 1}}, Merges: []control.QueueWork{{}}, More: map[string]int{"ready": 3}}
	if got := queueSummary(q); !strings.Contains(got, "3 ready") || !strings.HasSuffix(got, "1 waiting for turns · 0 integrations · 1 merge") {
		t.Error(got)
	}
	q.More["turns"] = 2
	if got := queueSummary(q); !strings.Contains(got, "4 turn entries") {
		t.Error(got)
	}
	pages := queuePages([]queueview.Block{{Text: strings.Repeat("🧪", MessageLimit)}}, MessageLimit)
	if units(pages[0]) > MessageLimit || !strings.HasSuffix(pages[0], "engine queue") {
		t.Error("missing pointer or oversized message")
	}
}
