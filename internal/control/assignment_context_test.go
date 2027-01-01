package control

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func contextBy(t *testing.T, s Service, a Actor, id string) AssignmentContext {
	t.Helper()
	return *call(t, s, a, Request{Op: OpAssignmentShow, ID: id}).Context
}

// A reader with none of the conversation finds what it is to do, how far that
// came, what it asked and what it waits for, and nothing that was typed.
func TestAContextRebuildsTheWorkWithoutTheConversation(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	as, a := started(t, w.s, spawned(t, w.s, w.executor, "Compare the caches", func(q *AssignmentRequest) {
		q.Deliverable, q.Constraints, q.Brief, q.Work = "A table", "No new library", "The background", []string{w.single.ID, w.other.ID}
	}))
	child := spawned(t, w.s, a, "Measure the first")
	over := ends(t, w.s, spawned(t, w.s, a, "Measure the second"), "Forty")
	answered := asking(t, w.s, a, as, Request{Body: "Which load?"})
	call(t, w.s, w.executor, Request{Op: "reply", ReplyTo: answered.ID, Body: "The nightly one"})
	call(t, w.s, w.planner, Request{Op: "say", ID: as.ID, Body: "Mind the disk"})
	call(t, w.s, op, Request{Op: "say", ID: as.ID, Body: "Mind the clock"})
	call(t, w.s, a, Request{Op: "say", ID: as.ID, Body: "A note of its own"})
	open := asking(t, w.s, a, as, Request{Body: "Publish the numbers?", Class: "outward or costly"})
	call(t, w.s, a, putFileRequest(as.ID, "raw.csv", []byte("1,2")))
	as = stepped(t, w.s, a, onIt(OpAssignmentCheckpoint, as, "The first is measured"))
	as = stepped(t, w.s, a, Request{Op: OpAssignmentWait, ID: as.ID, Version: as.Version, WaitFor: []string{child.ID}})
	storeWrite(t, w.s, func(tx *Tx) {
		tx.AppendUpdate(a, Request{ID: as.ID}, KindPaneMessage, "typed secret", w.s.now())
		tx.AppendUpdate(a, Request{ID: as.ID, ReplyTo: open.ID}, KindPaneAnswer, "picked secret", w.s.now())
	})
	stepped(t, w.s, coordinatorActor, onIt(OpAssignmentFail, as, "The host went"))
	failed := assignmentOf(t, w.s, as.ID)
	as, next := started(t, w.s, stepped(t, w.s, w.executor, onIt(OpAssignmentRetry, failed, "")))

	for name, by := range map[string]Actor{"its next conversation": next, "another session": w.planner} {
		got := contextBy(t, w.s, by, as.ID)
		if got.Assignment.Objective != "Compare the caches" || got.Assignment.Constraints != "No new library" || got.Assignment.Brief != "The background" ||
			got.Assignment.Checkpoint == nil || got.Assignment.Checkpoint.Text != "The first is measured" || got.Assignment.Requester.ID != w.own.ID || len(got.Cut) != 0 {
			t.Errorf("%s reads %s", name, Encode(got.Assignment))
		}
		if got.Initiative == nil || got.Initiative.ID != w.in.ID || len(got.Work) != 2 || got.Work[0].ID != w.single.ID || got.Work[1].Kind != KindInitiative {
			t.Errorf("%s: linked to %s and %s", name, Encode(got.Initiative), Encode(got.Work))
		}
		if len(got.Children) != 2 || got.Children[0].ID != child.ID || got.Children[1].ID != over.ID || got.Children[1].State != AssignmentCompleted {
			t.Errorf("%s: children %s", name, Encode(got.Children))
		}
		if len(got.Files) != 1 || got.Files[0].Name != "raw.csv" {
			t.Errorf("%s: files %s", name, Encode(got.Files))
		}
		i := slices.IndexFunc(got.Questions, func(q ContextQuestion) bool { return q.ID == answered.ID })
		if len(got.Questions) != 2 || i < 0 || got.Questions[i].Answered != "The nightly one" || got.Questions[i].By != w.executor.Name || got.Questions[1-i].Class == "" {
			t.Errorf("%s: questions %s", name, Encode(got.Questions))
		}
		if m := got.Messages; len(m) != 2 || m[0].Text != "Mind the clock" || m[0].By != op.Name || m[1].Text != "Mind the disk" || m[1].By != w.planner.Name {
			t.Errorf("%s: messages %s", name, Encode(m))
		}
		if private := strings.Contains(Encode(got), "typed secret") || by.Name != next.Name && strings.Contains(Encode(got), "picked secret"); private {
			t.Errorf("%s reads what was typed: %s", name, Encode(got))
		}
	}
}

// Whatever an assignment gathers, its context stays small, and says what it
// leaves out.
func TestAContextIsBounded(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	long := strings.Repeat("é", MaxRepairBody/2)
	as, a := started(t, w.s, spawned(t, w.s, w.executor, "Much", func(q *AssignmentRequest) { q.Deliverable, q.Constraints, q.Brief = long, long, long }))
	as = stepped(t, w.s, a, onIt(OpAssignmentCheckpoint, as, long))
	first := asking(t, w.s, a, as, Request{Body: "Open from the start " + long[:30_000]})
	if q := contextBy(t, w.s, a, as.ID).Questions[0]; !q.Cut || len([]rune(q.Text)) != contextText+1 {
		t.Errorf("a long question: %d characters, cut %v", len([]rune(q.Text)), q.Cut)
	}
	for i := range contextRows + 2 {
		spawned(t, w.s, a, fmt.Sprint("Part ", i))
		call(t, w.s, a, putFileRequest(as.ID, fmt.Sprintf("f%02d", i), []byte("x")))
		q := asking(t, w.s, a, as, Request{Body: fmt.Sprint("Question ", i)})
		call(t, w.s, w.executor, Request{Op: "reply", ReplyTo: q.ID, Body: long})
		call(t, w.s, w.executor, Request{Op: "say", ID: as.ID, Body: long})
	}
	stepped(t, w.s, a, onIt(OpAssignmentFinish, as, long))
	got := contextBy(t, w.s, w.executor, as.ID)
	if len(got.Children) != contextRows || len(got.Questions) != contextRows || len(got.Files) != contextRows || !got.MoreChildren || !got.MoreQuestions || !got.MoreFiles {
		t.Errorf("%d children, %d questions, %d files", len(got.Children), len(got.Questions), len(got.Files))
	}
	if len(got.Messages) != contextRows || !got.MoreMessages {
		t.Errorf("%d messages", len(got.Messages))
	}
	if want := []string{"deliverable", "constraints", "brief", "checkpoint", "result"}; !slices.Equal(got.Cut, want) || len(Encode(got)) > 200_000 {
		t.Errorf("cut %v, %d bytes", got.Cut, len(Encode(got)))
	}
	if assignmentOf(t, w.s, as.ID).Result.Text != long {
		t.Error("the whole result is not kept")
	}
	// The open question, the oldest, was first until the end withdrew it.
	if got.Questions[0].ID == first.ID {
		t.Error("a withdrawn question comes first")
	}
	reject(t, w.s, w.executor, spawning("x", func(q *AssignmentRequest) { q.Brief = long + "x" }), 400)
}

// A long history and a long list come in pages that each fit a reply, and miss
// nothing.
func TestHistoriesAndListsArePaged(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	as, a := started(t, w.s, spawned(t, w.s, w.executor, "Long"))
	short, b := started(t, w.s, spawned(t, w.s, w.executor, "Many"))
	for range 40 {
		as = stepped(t, w.s, a, onIt(OpAssignmentCheckpoint, as, strings.Repeat("x", MaxRepairBody)))
	}
	for range 198 {
		short = stepped(t, w.s, b, onIt(OpAssignmentCheckpoint, short, "x"))
	}
	read := func(id string) (seen, pages int) {
		for after := 0; ; {
			out := call(t, w.s, w.executor, Request{Op: "updates", ID: id, After: after})
			if size := len(Encode(out)); size > maxBody {
				t.Fatalf("a page of %d bytes", size)
			}
			seen, pages = seen+len(out.Updates), pages+1
			if out.RecordNext == nil {
				return seen, pages
			}
			after = out.RecordNext.Sequence
		}
	}
	if seen, pages := read(""); seen < 240 || pages < 3 {
		t.Errorf("%d updates of all in %d pages", seen, pages)
	}
	if seen, pages := read(as.ID); seen != 42 || pages == 1 {
		t.Errorf("%d long updates in %d pages", seen, pages)
	}
	// Two hundred are one page, with nothing after it, and one more makes two.
	if seen, pages := read(short.ID); seen != 200 || pages != 1 {
		t.Errorf("%d updates in %d pages", seen, pages)
	}
	stepped(t, w.s, b, onIt(OpAssignmentCheckpoint, short, "x"))
	if seen, pages := read(short.ID); seen != 201 || pages != 2 {
		t.Errorf("%d updates in %d pages", seen, pages)
	}

	for i := range assignmentPage + 1 {
		spawned(t, w.s, a, fmt.Sprint("Part ", i))
	}
	page := call(t, w.s, w.executor, Request{Op: OpAssignmentList, ID: as.ID})
	if len(page.Assignments) != assignmentPage || page.RecordNext == nil || page.RecordNext.Name != page.Assignments[assignmentPage-1].ID {
		t.Fatalf("a page of %d, next %+v", len(page.Assignments), page.RecordNext)
	}
	if rest := call(t, w.s, w.executor, Request{Op: OpAssignmentList, ID: as.ID, After: page.RecordNext.Sequence}); len(rest.Assignments) != 1 || rest.RecordNext != nil {
		t.Errorf("the last page: %s", Encode(rest))
	}
}

// Evidence of an assignment is kept in versions, saved over only by who read the
// last one, and stays as it was after the end.
func TestAnAssignmentKeepsItsEvidence(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	as, a := started(t, w.s, spawned(t, w.s, w.executor, "Find out"))
	call(t, w.s, a, putFileRequest(as.ID, "notes.md", []byte("one")))
	second := putFileRequest(strings.ToUpper(as.ID), "notes.md", []byte("two"))
	second.Version = 1
	if got := call(t, w.s, w.executor, second).Files; len(got) != 1 || got[0].Version != 2 {
		t.Errorf("saved %+v", got)
	}
	stale := putFileRequest(as.ID, "notes.md", []byte("mine"))
	stale.Version = 1
	reject(t, w.s, a, stale, 409)
	stepped(t, w.s, a, onIt(OpAssignmentFinish, as, "Found"))
	late := putFileRequest(as.ID, "more.md", []byte("x"))
	reject(t, w.s, w.executor, late, 409)
	reject(t, w.s, w.executor, Request{Op: OpFileRemove, ID: as.ID, File: &InitiativeFileRequest{Name: "notes.md"}}, 409)
	get := Request{Op: OpFileGet, ID: as.ID, File: &InitiativeFileRequest{Name: "notes.md"}, Version: 1}
	if got := call(t, w.s, w.planner, get); got.Blob == nil || got.Files[0].Hash != digest([]byte("one")) {
		t.Errorf("the first version: %+v", got.Files)
	}
	if got := call(t, w.s, w.planner, Request{Op: OpFileList, ID: as.ID}).Files; len(got) != 2 {
		t.Errorf("listed %+v", got)
	}
	far := spawned(t, w.s, op, "Far", func(q *AssignmentRequest) { q.Repo = w.farPlan.Repo })
	for _, r := range []Request{putFileRequest(far.ID, "x", []byte("x")), {Op: OpFileList, ID: far.ID}, {Op: OpAssignmentShow, ID: far.ID}} {
		reject(t, w.s, a, r, 403)
	}
}

// Of two changes made from one version, one is refused.
func TestConcurrentChangesOfAnAssignmentDoNotUndoEachOther(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	as, a := started(t, w.s, spawned(t, w.s, w.executor, "Find out"))
	got := make(chan int, 2)
	for _, text := range []string{"One", "Two"} {
		go func() { got <- refusedWith(t, w.s, a, onIt(OpAssignmentCheckpoint, as, text)) }()
	}
	if codes := []int{<-got, <-got}; !slices.Contains(codes, 0) || !slices.Contains(codes, 409) {
		t.Errorf("HTTP %v", codes)
	}
}
