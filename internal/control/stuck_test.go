package control

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

var stuckAt = time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC)

// entryIDs are the IDs of the stuck entries, in order.
func entryIDs(entries []Stuck) []string {
	out := []string{}
	for _, e := range entries {
		out = append(out, e.ID)
	}
	return out
}

// stuckWorld is a store with a coordinated plan, p2, whose task t3 runs in
// session a4 on devbox and whose task t5 waits to start.
func stuckWorld(tx *Tx) {
	tx.PutItem(Item{ID: "r1", Kind: "repo", Slug: "example/demo"})
	tx.PutItem(Item{ID: "p2", Kind: "plan", Repo: "r1", State: "planned", Title: "Search", Coordinating: true, ApprovedVersion: 1, Attempt: "a9"})
	tx.PutItem(Item{ID: "t3", Kind: "task", Repo: "r1", Plan: "p2", State: "running", Title: "Index", Attempt: "a4", Version: 7})
	tx.PutItem(Item{ID: "t5", Kind: "task", Repo: "r1", Plan: "p2", State: "todo", Title: "Query"})
	tx.PutAttempt(Attempt{ID: "a4", Item: "t3", State: "running", Host: "devbox", Harness: "h", Started: stuckAt})
	tx.PutAttempt(Attempt{ID: "a9", Item: "p2", State: "ended", Ended: stuckAt})
}

func change[T any](put func(T), v T, by func(*T)) { by(&v); put(v) }

func changeItem(tx *Tx, id string, by func(*Item))       { change(tx.PutItem, tx.item(id), by) }
func changeAttempt(tx *Tx, id string, by func(*Attempt)) { change(tx.PutAttempt, tx.attempt(id), by) }

func readStuck(t *testing.T, s Service, now time.Time) []Stuck {
	t.Helper()
	var out []Stuck
	if err := s.Store.Read(bg, func(tx *Tx) error { out = StuckItems(tx, now); return nil }); err != nil {
		t.Fatal(err)
	}
	return out
}

// sessionCause is a standing cause found on t3's session.
func sessionCause(reason string) func(*Tx) {
	return func(tx *Tx) {
		tx.putCauses("p2", []Cause{{Item: "t3", Reason: reason, Key: "s", Attempt: "a4", Text: "Its session stands still.", Next: "engine attach t3"}}, stuckAt)
	}
}

func escalated(tx *Tx) {
	tx.PutIncident(Incident{ID: "i1", IncidentKey: IncidentKey{Class: "session", Cause: "idle", Target: "t3"}, Escalated: stuckAt, Escalation: "the budget is spent"})
}

func dispatchingT3(by func(*Attempt)) func(*Tx) {
	return func(tx *Tx) {
		changeAttempt(tx, "a4", func(at *Attempt) { at.State = "dispatching"; by(at) })
	}
}

func refusedAt(host string, w RefusedWait) func(*Tx) {
	return func(tx *Tx) {
		tx.PutHost(host, HostRecord{Refusals: map[string]RefusedAsk{"h": {Items: map[string]RefusedWait{"t5": w}}}})
	}
}

// Every reason starts with its cause, at its limit and not before, and ends
// with the cause.
func TestEachReasonStartsAtItsLimitAndEndsWithItsCause(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		cause func(*Tx)
		// limit is how long the cause must last; ends is what ends it.
		limit time.Duration
		ends  func(*Tx)
		want  Stuck
	}{
		"an open question": {
			cause: func(tx *Tx) {
				tx.PutUpdate(Update{ID: 20, Item: "t3", Kind: "ask", Recipient: "operator", RequiresReply: true, At: stuckAt, Body: "Which index?"})
			},
			ends: func(tx *Tx) { tx.PutUpdate(Update{ID: 21, Item: "t3", Kind: "resolved", ReplyTo: 20}) },
			want: Stuck{ID: "t3/question/20", Text: "Which index?", Next: `engine resolve 20 "<answer>"`, Question: 20},
		},
		"a waiting session": {cause: sessionCause(StuckWaiting), ends: func(tx *Tx) { tx.putCauses("p2", nil, stuckAt) },
			want: Stuck{ID: "t3/waiting", Text: "Its session stands still.", Next: "engine attach t3"}},
		"a quiet session that ends": {cause: sessionCause(StuckQuiet), ends: func(tx *Tx) { changeAttempt(tx, "a4", func(at *Attempt) { at.State = "ended" }) },
			want: Stuck{ID: "t3/quiet", Text: "Its session stands still.", Next: "engine attach t3"}},
		"a quiet session replaced": {cause: sessionCause(StuckQuiet), ends: func(tx *Tx) { changeItem(tx, "t3", func(it *Item) { it.Attempt = "a10" }) },
			want: Stuck{ID: "t3/quiet", Text: "Its session stands still.", Next: "engine attach t3"}},
		"a raised hand with no question": {
			cause: func(tx *Tx) {
				changeItem(tx, "t3", func(it *Item) { it.State = "needs-human" })
				tx.PutUpdate(Update{ID: 20, Item: "t3", Kind: "state", At: stuckAt, Body: "needs-human"})
			},
			limit: StallWait, ends: func(tx *Tx) { changeItem(tx, "t3", func(it *Item) { it.State = "running" }) },
			want: Stuck{ID: "t3/waiting", Text: "It is at needs-human with no question open, so nothing says what it needs.", Next: "engine attach t3"},
		},
		"recovery gave up": {cause: escalated, ends: func(tx *Tx) {
			tx.PutIncident(Incident{ID: "i1", IncidentKey: IncidentKey{Class: "session", Cause: "idle", Target: "t3"}, State: IncidentClosed})
		}, want: Stuck{ID: "t3/recovery", Text: "Recovery gave up on its session incident i1 (idle): the budget is spent.", Next: "engine recovery status"}},
		"recovery only advises": {cause: func(tx *Tx) {
			tx.PutIncident(Incident{ID: "i1", IncidentKey: IncidentKey{Class: "session", Cause: "idle", Target: "t3"}, Actions: []RecoveryAction{
				{Action: "nudge", Target: "t3", Mode: ModeAdvise, Status: ActionProposed, Reason: "it waits", Recorded: stuckAt}}})
		}, ends: func(tx *Tx) {
			tx.PutIncident(Incident{ID: "i1", IncidentKey: IncidentKey{Class: "session", Cause: "idle", Target: "t3"}, State: IncidentClosed})
		},
			want: Stuck{ID: "t3/recovery", Text: "Recovery recommends nudge on t3 and does nothing itself (i1, idle): it waits.", Next: "engine recovery status"}},
		"recovery holds it": {
			cause: func(tx *Tx) {
				changeItem(tx, "t5", func(it *Item) { it.Held, it.HeldBy = true, HeldByRecovery })
				tx.PutUpdate(Update{ID: 20, Item: "t5", Kind: "held", At: stuckAt, Body: "recovery held the task (it crashes)"})
			},
			ends: func(tx *Tx) { changeItem(tx, "t5", func(it *Item) { it.Held, it.HeldBy = false, "" }) },
			want: Stuck{ID: "t5/recovery", Text: "Recovery held the task (it crashes).", Next: "engine task resume t5"},
		},
		"its own session stopped it": {
			cause: func(tx *Tx) {
				changeItem(tx, "t5", func(it *Item) { it.Held, it.HeldBy = true, HeldBySession })
				tx.PutUpdate(Update{ID: 20, Item: "t5", Kind: "execution-ended", At: stuckAt, Body: "stopped: the card is wrong"})
			},
			ends: func(tx *Tx) { changeItem(tx, "t5", func(it *Item) { it.Held, it.HeldBy = false, "" }) },
			want: Stuck{ID: "t5/blocked", Text: "Its own session stopped it, and no pass resumes it: the card is wrong.", Next: "engine task resume t5"},
		},
		"a failed task": {
			cause: func(tx *Tx) {
				changeItem(tx, "t3", func(it *Item) { it.State = "failed" })
				changeAttempt(tx, "a4", func(at *Attempt) { at.State, at.Reason, at.Ended = "ended", EndFailed, stuckAt })
			},
			ends: func(tx *Tx) { changeItem(tx, "t3", func(it *Item) { it.State = "todo" }) },
			want: Stuck{ID: "t3/failed", Text: "The task failed after its session died too often.", Next: "engine task state t3 --version 7 --state todo"},
		},
		"a task its session gave up": {
			cause: func(tx *Tx) {
				changeItem(tx, "t3", func(it *Item) { it.State = "failed" })
				tx.PutUpdate(Update{ID: 20, Item: "t3", Kind: "state", At: stuckAt, Body: "failed"})
			},
			ends: func(tx *Tx) { changeItem(tx, "t3", func(it *Item) { it.State = "todo" }) },
			want: Stuck{ID: "t3/failed", Text: "Its session gave the task up as failed.", Next: "engine task state t3 --version 7 --state todo"},
		},
		"a failed planner": {
			cause: func(tx *Tx) {
				changeItem(tx, "p2", func(it *Item) { it.State, it.Coordinating = "approved", false })
				changeAttempt(tx, "a9", func(at *Attempt) { at.Reason = EndFailed })
			},
			ends: func(tx *Tx) { tx.PutUpdate(Update{ID: 20, Item: "p2", Kind: "stop", At: stuckAt.Add(time.Minute)}) },
			want: Stuck{ID: "p2/failed", Text: "Its planner failed, so the plan's coordination stopped.", Next: "engine run p2"},
		},
		"a lint that fails": {
			cause: func(tx *Tx) {
				tx.putCauses("p2", []Cause{{Item: "p2", Reason: StuckFailed, Key: "lint", Text: "Its lint fails."}}, stuckAt)
			},
			ends: func(tx *Tx) { changeItem(tx, "p2", func(it *Item) { it.Coordinating = false }) },
			want: Stuck{ID: "p2/failed", Text: "Its lint fails."},
		},
		"refused starts": {
			cause: dispatchingT3(func(at *Attempt) { at.Refusals, at.RefusedSince, at.Refusal = 3, stuckAt, "no space" }), limit: RefusedWaitLimit,
			ends: func(tx *Tx) { changeAttempt(tx, "a4", func(at *Attempt) { at.State = "running" }) },
			want: Stuck{ID: "t3/refused", Text: "Host devbox has refused to start it with h for over 30 minutes: no space.", Next: "engine setup --host devbox", Shared: "refused/devbox/h"},
		},
		"starts refused before placement": {
			cause: refusedAt("mac", RefusedWait{Since: stuckAt}), limit: RefusedWaitLimit,
			ends: func(tx *Tx) { tx.PutHost("mac", HostRecord{}) },
			want: Stuck{ID: "t5/refused", Text: "Host mac has refused to start it with h for over 30 minutes.", Next: "engine setup --host mac", Shared: "refused/mac/h"},
		},
		"a launch with no known outcome": {
			cause: dispatchingT3(func(at *Attempt) { at.Launching = true }), limit: RefusedWaitLimit,
			ends: func(tx *Tx) { changeAttempt(tx, "a4", func(at *Attempt) { at.State = "running" }) },
			want: Stuck{ID: "t3/blocked", Text: "Its launch on devbox has no known outcome, so its dispatch stays reserved.", Next: `engine attempt reconcile a4 "<evidence>"`},
		},
		"a dispatch that waits for its key": {
			cause: dispatchingT3(func(at *Attempt) { at.ReplayWait = "the key is gone" }),
			ends:  func(tx *Tx) { changeAttempt(tx, "a4", func(at *Attempt) { at.ReplayWait = "" }) },
			want:  Stuck{ID: "t3/blocked", Text: "Its dispatch to devbox stays reserved: the key is gone.", Next: `engine attempt reconcile a4 "<evidence>"`},
		},
		"a wait on a stopped plan": {
			cause: func(tx *Tx) {
				tx.PutItem(Item{ID: "p7", Kind: "plan", Repo: "r1", State: "planned", Title: "Base"})
				tx.PutItem(Item{ID: "p8", Kind: "plan", Repo: "r1", State: "planned", After: []string{"p7"}, AfterNotice: "n", AfterSince: stuckAt})
			},
			ends: func(tx *Tx) { changeItem(tx, "p7", func(it *Item) { it.Coordinating = true }) },
			want: Stuck{ID: "p8/blocked", Text: "What it waits on cannot finish without you: p7 is not running.", Next: "engine plan show p8", On: []string{"p7"}},
		},
		"a suspended task's wait": {
			cause: func(tx *Tx) {
				tx.PutItem(Item{ID: "p7", Kind: "plan", Repo: "r1", State: "planned", Title: "Base"})
				changeItem(tx, "t3", func(it *Item) {
					it.State, it.Depends, it.AfterNotice, it.AfterSince = "todo", []string{"p7"}, "n", stuckAt
				})
				changeAttempt(tx, "a4", func(at *Attempt) { at.State, at.Reason = "ended", EndWaiting })
			},
			ends: func(tx *Tx) { changeItem(tx, "p7", func(it *Item) { it.State = "done" }) },
			want: Stuck{ID: "t3/blocked", Text: "What it waits on cannot finish without you: p7 is not running.", Next: "engine task show t3", On: []string{"p7"}},
		},
		"a missing integration branch": {
			cause: func(tx *Tx) {
				changeItem(tx, "p2", func(it *Item) { it.Integration = &Integration{Branch: "plan/search", Tip: "abc", Missing: true} })
				tx.PutUpdate(Update{ID: 20, Item: "p2", Kind: KindIntegrationMissing, At: stuckAt})
			},
			ends: func(tx *Tx) { changeItem(tx, "p2", func(it *Item) { it.Integration = &Integration{Tip: "abc"} }) },
			want: Stuck{ID: "p2/branch", Text: "Its integration branch plan/search is missing on origin, so nothing integrates until it is back at abc.", Next: "git push origin abc:refs/heads/plan/search"},
		},
		"a moved integration branch": {
			cause: func(tx *Tx) {
				changeItem(tx, "p2", func(it *Item) { it.Integration = &Integration{Branch: "plan/search", Tip: "abc", Moved: "def"} })
				tx.PutUpdate(Update{ID: 20, Item: "p2", Kind: KindIntegrationMissing, At: stuckAt})
			},
			ends: func(tx *Tx) { changeItem(tx, "p2", func(it *Item) { it.Integration = &Integration{Tip: "def"} }) },
			want: Stuck{ID: "p2/branch", Text: "Its integration branch plan/search is at def, which engine did not put there, so nothing integrates until it is back at abc.", Next: "engine updates p2"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := service(t)
			edit(t, s.Store, stuckWorld)
			if got := readStuck(t, s, stuckAt.Add(24*time.Hour)); len(got) != 0 {
				t.Fatalf("stuck without a cause: %+v", got)
			}
			edit(t, s.Store, c.cause)
			if c.limit > 0 {
				if got := readStuck(t, s, stuckAt.Add(c.limit-time.Second)); len(got) != 0 {
					t.Errorf("stuck before the limit: %+v", got)
				}
			}
			got := readStuck(t, s, stuckAt.Add(c.limit))
			want := c.want
			want.Item, want.Reason, _ = strings.Cut(want.ID, "/")
			want.Reason, _, _ = strings.Cut(want.Reason, "/")
			if len(got) != 1 {
				t.Fatalf("stuck %+v, want %s alone", got, want.ID)
			}
			if !slices.Contains(StuckReasons, want.Reason) || got[0].Name != "demo-"+want.Item {
				t.Errorf("entry %+v", got[0])
			}
			got[0].Name, got[0].Title, got[0].Plan = "", "", ""
			if want.Since = stuckAt; !reflect.DeepEqual(got[0], want) {
				t.Errorf("entry\n%+v, want\n%+v", got[0], want)
			}
			edit(t, s.Store, c.ends)
			if got := readStuck(t, s, stuckAt.Add(24*time.Hour)); len(got) != 0 {
				t.Errorf("still stuck once its cause ended: %+v", got)
			}
		})
	}
}

// An item something else will move on, or that the operator stopped, is not
// stuck, however long its cause has stood.
func TestWhatIsNotStuck(t *testing.T) {
	t.Parallel()
	recovering := func(tx *Tx) {
		tx.PutIncident(Incident{ID: "i1", IncidentKey: IncidentKey{Class: "dispatch", Cause: "refused", Target: "t3"}, State: IncidentOpen})
	}
	all := func(fns ...func(*Tx)) func(*Tx) {
		return func(tx *Tx) {
			for _, fn := range fns {
				fn(tx)
			}
		}
	}
	item := func(id string, by func(*Item)) func(*Tx) { return func(tx *Tx) { changeItem(tx, id, by) } }
	stopped := item("p2", func(it *Item) { it.Coordinating = false })
	branchGone := item("p2", func(it *Item) { it.Integration = &Integration{Tip: "abc", Missing: true} })
	failed := item("t3", func(it *Item) { it.State = "failed" })
	for name, set := range map[string]func(*Tx){
		"a waiting session queued to merge": all(sessionCause(StuckWaiting), func(tx *Tx) { tx.PutQueueEntry(QueueEntry{Task: "t3", Repo: "r1", Phase: QueueCheck}) }),
		"recovery's incident at a limit that resets": all(escalated, func(tx *Tx) {
			changeAttempt(tx, "a4", func(at *Attempt) { at.Limited, at.ResetsAt = true, stuckAt.Add(48*time.Hour).Unix() })
		}),
		"recovery's proposal at a limit that resets": func(tx *Tx) {
			tx.PutIncident(Incident{ID: "i1", IncidentKey: IncidentKey{Class: "limit", Cause: "usage-limit", Target: "t3"}, Actions: []RecoveryAction{
				{Action: "resume", Target: "t3", Mode: ModeAdvise, Status: ActionProposed, Reason: "It resets.", Recorded: stuckAt}}})
			changeAttempt(tx, "a4", func(at *Attempt) { at.Limited, at.ResetsAt = true, stuckAt.Add(48*time.Hour).Unix() })
		},
		"refusals recovery handles":          all(recovering, dispatchingT3(func(at *Attempt) { at.Refusals, at.RefusedSince = 3, stuckAt })),
		"an unknown launch recovery handles": all(recovering, dispatchingT3(func(at *Attempt) { at.Launching = true })),
		"a raised hand recovery handles":     all(recovering, item("t3", func(it *Item) { it.State = "needs-human" })),
		"a session of a stopped plan":        all(sessionCause(StuckWaiting), stopped),
		"a failed task of a stopped plan":    all(failed, stopped),
		"a failed task of a cancelled plan":  all(failed, item("p2", func(it *Item) { it.State, it.Coordinating = StateCancelled, false })),
		"a missing branch of a stopped plan": all(branchGone, stopped),
		"refusals of a stopped plan's task":  all(refusedAt("mac", RefusedWait{Since: stuckAt}), stopped),
		"a task the operator holds":          all(refusedAt("mac", RefusedWait{Since: stuckAt}), item("t5", func(it *Item) { it.Held = true })),
		"a plan that waits on one that runs": func(tx *Tx) {
			tx.PutItem(Item{ID: "p8", Kind: "plan", Repo: "r1", State: "planned", After: []string{"p2"}})
		},
		"a host's incident": func(tx *Tx) {
			tx.PutIncident(Incident{ID: "i1", IncidentKey: IncidentKey{Class: "host", Cause: "disk", Host: "devbox"}, Escalated: stuckAt})
		},
		"a fleet question": func(tx *Tx) {
			tx.PutUpdate(Update{ID: 20, Host: "mac", Kind: "ask", Recipient: "operator", RequiresReply: true, At: stuckAt})
		},
		"a message and a notice": func(tx *Tx) {
			put(tx, Update{ID: 20, Item: "t3", Kind: "say", Recipient: "operator"}, Update{ID: 21, Item: "t3", Kind: "say", Recipient: "operator", Parts: Parts{Notice: NoticeStuck}})
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := service(t)
			edit(t, s.Store, stuckWorld)
			edit(t, s.Store, set)
			if got := readStuck(t, s, stuckAt.Add(24*time.Hour)); len(got) != 0 {
				t.Errorf("stuck: %+v", got)
			}
		})
	}
}

// A question, or a cause that explains why a session stands still, leaves
// the wait itself out; a refusal a fleet question covers names it.
func TestOneProblemIsToldOnce(t *testing.T) {
	t.Parallel()
	s := service(t)
	edit(t, s.Store, func(tx *Tx) {
		stuckWorld(tx)
		sessionCause(StuckWaiting)(tx)
		tx.PutUpdate(Update{ID: 20, Item: "p2", Task: "t3", Kind: "ask", Recipient: "operator", RequiresReply: true, At: stuckAt, Body: "Which?"})
		tx.PutUpdate(Update{ID: 21, Host: "mac", Kind: "ask", Recipient: "operator", RequiresReply: true, At: stuckAt, Body: "Stop?"})
		refusedAt("mac", RefusedWait{Since: stuckAt, Question: 21})(tx)
	})
	got := readStuck(t, s, stuckAt.Add(time.Hour))
	if want := []string{"t3/question/20", "t5/refused"}; !slices.Equal(entryIDs(got), want) || got[1].Question != 21 {
		t.Fatalf("stuck %+v, want %v", got, want)
	}
	edit(t, s.Store, func(tx *Tx) { tx.PutUpdate(Update{ID: 22, Kind: "resolved", ReplyTo: 21}) })
	if got := readStuck(t, s, stuckAt.Add(time.Hour)); len(got) != 2 || got[1].Question != 0 {
		t.Fatalf("a resolved question still covers it: %+v", got)
	}
}

// Causes of one item and reason are one entry, from the oldest, and a cause
// found again keeps when it began; another key is another spell.
func TestStandingCausesKeepTheirStartAndMerge(t *testing.T) {
	t.Parallel()
	s := service(t)
	clock := stuckAt
	s.Now = func() time.Time { return clock }
	edit(t, s.Store, stuckWorld)
	saw := func(causes ...Cause) {
		t.Helper()
		if err := s.SawCauses("p2", causes); err != nil {
			t.Fatal(err)
		}
	}
	place := Cause{Item: "t5", Reason: StuckBlocked, Key: "placement", Text: "No host can run it."}
	saw(place)
	clock = clock.Add(time.Hour)
	saw(place, Cause{Item: "t5", Reason: StuckBlocked, Key: "push", Text: "Its push fails.", Next: "engine updates t5"})
	got := readStuck(t, s, clock)
	if len(got) != 1 || !got[0].Since.Equal(stuckAt) || got[0].Text != "No host can run it. Its push fails." || got[0].Next != "engine updates t5" {
		t.Fatalf("merged entry %+v", got)
	}
	place.Key = "placement/2"
	saw(place)
	if got = readStuck(t, s, clock); len(got) != 1 || !got[0].Since.Equal(clock) {
		t.Fatalf("a new spell kept the old start: %+v", got)
	}
	if err := s.AddCause("p2", Cause{Item: "p2", Reason: StuckBlocked, Key: "configuration", Text: "The configuration is not valid."}); err != nil {
		t.Fatal(err)
	}
	if got = readStuck(t, s, clock); !slices.Equal(entryIDs(got), []string{"p2/blocked", "t5/blocked"}) {
		t.Fatalf("an added cause: %v", entryIDs(got))
	}
	// A stop, and a pass's sweep, forget them; a run starts clean.
	call(t, s, op, Request{Op: "stop", ID: "p2"})
	call(t, s, op, Request{Op: "run", ID: "p2"})
	if got = readStuck(t, s, clock); len(got) != 0 {
		t.Fatalf("causes outlived the stop: %+v", got)
	}
	saw(place)
	edit(t, s.Store, func(tx *Tx) { changeItem(tx, "p2", func(it *Item) { it.Coordinating = false }) })
	startWaiting(t, s)
	edit(t, s.Store, func(tx *Tx) {
		if got := tx.allCauses(); len(got) != 0 {
			t.Errorf("the sweep left %+v", got)
		}
	})
}

// A question asked about refusals covers the refused start from the first,
// though a stop of the plan dated the wait it asks about later.
func TestARefusalsQuestionCoversAnOlderRefusal(t *testing.T) {
	t.Parallel()
	s := service(t)
	edit(t, s.Store, func(tx *Tx) {
		stuckWorld(tx)
		dispatchingT3(func(at *Attempt) { at.Refusals, at.RefusedSince, at.Refusal = 3, stuckAt, "no space" })(tx)
		tx.PutUpdate(Update{ID: 21, Host: "devbox", Kind: "ask", Recipient: "operator", RequiresReply: true, At: stuckAt.Add(25 * time.Minute), Body: "Stop?"})
		tx.PutHost("devbox", HostRecord{Refusals: map[string]RefusedAsk{"h": {Items: map[string]RefusedWait{"t3": {Since: stuckAt.Add(15 * time.Minute), Question: 21}}}}})
	})
	for minutes, want := range map[time.Duration]int{29: 0, 31: 1, 46: 1} {
		got := readStuck(t, s, stuckAt.Add(minutes*time.Minute))
		if len(got) != want || want == 1 && (got[0].ID != "t3/refused" || got[0].Question != 21) {
			t.Errorf("after %d minutes: stuck %+v, want %d entries, question 21's", minutes, got, want)
		}
	}
}

// A delivery that a merge refused for good is stuck until the task asks to
// merge again or closes.
func TestARefusedDeliveryBlocksUntilTheTaskAsksAgain(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, worker, _ := running(t, s)
	call(t, s, op, Request{Op: "run", ID: task.Plan})
	call(t, s, worker, Request{Op: "state", ID: task.ID, Version: 2, State: "in-review", Item: Item{PR: good().PR}})
	edit(t, s.Store, func(tx *Tx) {
		tellBlocked(tx, task.ID, 0, NoticeOf(NoticeGeneric, "It left the queue.", "", ""), s.now())
	})
	if got := readStuck(t, s, s.now()); len(got) != 0 {
		t.Fatalf("commentary made it stuck: %+v", got)
	}
	refused := func(tx *Tx) {
		tellBlocked(tx, task.ID, 0, NoticeOf(NoticeStuck, "It merged at another head.", "d", ""), s.now())
	}
	edit(t, s.Store, refused)
	if got := readStuck(t, s, s.now()); len(got) != 1 || got[0].ID != task.ID+"/blocked" || got[0].Next != "engine updates "+task.ID {
		t.Fatalf("stuck %+v", got)
	}
	call(t, s, worker, ready(task.ID, good()))
	if got := readStuck(t, s, s.now()); len(got) != 0 {
		t.Fatalf("still stuck after a new request: %+v", got)
	}
}

// A stop a session made on its own judgement leaves the task stuck; one the
// operator lately spoke of is theirs.
func TestASessionsOwnStopIsStuckUnlessTheOperatorSpoke(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		speak func(*Tx, Item, Attempt, time.Time)
		want  string
	}{
		"nobody spoke": {func(*Tx, Item, Attempt, time.Time) {}, HeldBySession},
		"the operator only ran, approved, edited and resumed": {func(tx *Tx, task Item, _ Attempt, now time.Time) {
			for _, kind := range []string{"run", "approve", "priority", "edited", "resumed"} {
				tx.AppendUpdate(op, Request{ID: task.ID}, kind, "", now)
				tx.AppendUpdate(op, Request{ID: task.Plan}, kind, "", now)
			}
		}, HeldBySession},
		"the operator answered it": {func(tx *Tx, task Item, _ Attempt, now time.Time) {
			tx.AppendUpdate(op, Request{ID: task.ID}, "resolved", "Stop it.", now)
		}, ""},
		"the operator typed": {func(tx *Tx, _ Item, at Attempt, now time.Time) {
			at.OperatorSpoke = now.Add(-time.Minute)
			tx.PutAttempt(at)
		}, ""},
		"the operator wrote on the plan": {func(tx *Tx, task Item, _ Attempt, now time.Time) {
			tx.AppendUpdate(op, Request{ID: task.Plan}, "say", "Stop it.", now)
		}, ""},
		"the operator wrote long ago": {func(tx *Tx, task Item, at Attempt, now time.Time) {
			at.OperatorSpoke = now.Add(-askedWithin)
			tx.PutAttempt(at)
			tx.AppendUpdate(op, Request{ID: task.ID}, "say", "Go on.", now.Add(-askedWithin-time.Minute))
		}, HeldBySession},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := service(t)
			clock := s.now()
			s.Now = func() time.Time { return clock }
			task, worker, at := running(t, s)
			call(t, s, op, Request{Op: "run", ID: task.Plan})
			clock = clock.Add(2 * time.Hour)
			edit(t, s.Store, func(tx *Tx) { c.speak(tx, tx.item(task.ID), tx.attempt(at.ID), clock) })
			call(t, s, worker, Request{Op: "task-stop", ID: task.ID, Body: "the card is wrong"})
			if got := itemOf(t, s, task.ID); !got.Held || got.HeldBy != c.want {
				t.Fatalf("held %v by %q, want by %q", got.Held, got.HeldBy, c.want)
			}
			if got := readStuck(t, s, clock); (len(got) == 1) != (c.want != "") {
				t.Fatalf("stuck %+v", got)
			}
		})
	}
}
