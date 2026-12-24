package control

import (
	"slices"
	"testing"
)

// Every notice kind has a class, and nothing else does: a new kind must say
// where the operator meets it.
func TestEveryNoticeKindHasAClass(t *testing.T) {
	t.Parallel()
	classes := []string{ClassQuestion, ClassCommentary, ClassStuck, ClassHost}
	for _, kind := range NoticeKinds {
		if !slices.Contains(classes, NoticeClasses[kind]) {
			t.Errorf("notice kind %q has no class; give it one in NoticeClasses", kind)
		}
	}
	if len(NoticeClasses) != len(NoticeKinds) {
		t.Errorf("%d kinds have a class, want the %d of NoticeKinds", len(NoticeClasses), len(NoticeKinds))
	}
	if got := NoticeClass(""); got != ClassCommentary {
		t.Errorf("a message with no kind is %q", got)
	}
}

func TestAHostsLogIsItsNoticesNewestFirst(t *testing.T) {
	t.Parallel()
	s := service(t)
	note := func(host, lead string) Update {
		return call(t, s, coordinatorActor, Request{Op: "say", Recipient: "operator", Host: host, Parts: NoticeOf(NoticeHost, lead, "", "")}).Updates[0]
	}
	first, second := note("mac", "The disk is full."), note("mac", "The disk has room.")
	note("devbox", "A tool is missing.")
	edit(t, s.Store, func(tx *Tx) {
		tx.PutUpdate(Update{ID: 900, Host: "mac", Kind: "ask", Recipient: "operator", RequiresReply: true})
	})
	read := func(r Request) []int {
		r.Op, r.ID = "host-log", "mac"
		var out []int
		for _, u := range call(t, s, op, r).Updates {
			out = append(out, u.ID)
		}
		return out
	}
	if got, want := read(Request{}), []int{second.ID, first.ID}; !slices.Equal(got, want) {
		t.Errorf("log %v, want %v", got, want)
	}
	if got, want := read(Request{Before: second.ID}), []int{first.ID}; !slices.Equal(got, want) {
		t.Errorf("log before %d: %v, want %v", second.ID, got, want)
	}
	reject(t, s, op, Request{Op: "host-log"}, 400)
	reject(t, s, coordinatorActor, Request{Op: "host-log", ID: "mac"}, 403)
	// A host notice names its host, and nothing else does.
	reject(t, s, coordinatorActor, Request{Op: "say", Recipient: "operator", Parts: NoticeOf(NoticeHost, "Which?", "", "")}, 400)
	reject(t, s, coordinatorActor, Request{Op: "say", Recipient: "operator", Host: "mac", Parts: NoticeOf(NoticeGeneric, "Hm.", "", "")}, 400)
	reject(t, s, op, Request{Op: "say", Recipient: "operator", Host: "mac", Body: "Hm."}, 400)
}
