package control

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestPartFields(t *testing.T) {
	t.Parallel()
	over := func(n int) string { return strings.Repeat("é", n+1) }
	for _, tc := range []struct {
		name string
		r    Request
		want string // a fragment of the refusal; empty for none
	}{
		{"an ask with every part", Request{Op: "ask", Parts: Parts{Lead: "Drop it?", Recommend: "Drop", Detail: "Why", Next: "engine resolve", Notice: NoticeQuestion}}, ""},
		{"a say with a lead", Request{Op: "say", Parts: Parts{Lead: "Done", Notice: NoticeRulings}}, ""},
		{"a body alone", Request{Op: "ask", Body: "Drop it?"}, ""},
		{"a body with a notice", Request{Op: "say", Body: "Done", Notice: NoticeGeneric}, ""},
		{"parts at their limits", Request{Op: "ask", Parts: Parts{Lead: over(LeadRunes)[2:], Recommend: over(RecommendRunes)[2:],
			Detail: over(DetailRunes)[2:], Next: over(NextRunes)[2:]}}, ""},
		{"a lead over", Request{Op: "ask", Parts: Parts{Lead: over(LeadRunes)}}, "lead has 221 characters; the limit is 220: keep the question in the lead and move the rest into the why (`engine ask --why`)"},
		{"a recommendation over", Request{Op: "ask", Parts: Parts{Lead: "a", Recommend: over(RecommendRunes)}}, "recommend has 151 characters; the limit is 150"},
		{"a detail over", Request{Op: "say", Parts: Parts{Lead: "a", Detail: over(DetailRunes)}}, "detail has 1101 characters; the limit is 1100"},
		{"a next step over", Request{Op: "say", Parts: Parts{Lead: "a", Next: over(NextRunes)}}, "next has 121 characters; the limit is 120"},
		{"parts without a lead", Request{Op: "ask", Parts: Parts{Detail: "Why"}}, "needs a lead"},
		{"a blank lead", Request{Op: "ask", Parts: Parts{Lead: " ", Detail: "Why"}}, "needs a lead"},
		{"parts and a body", Request{Op: "ask", Body: "Drop it?", Parts: Parts{Lead: "Drop it?"}}, "takes no body"},
		{"an unknown notice", Request{Op: "say", Body: "Done", Notice: "gossip"}, `notice "gossip" is not a notice kind`},
		{"a lead on reply", Request{Op: "reply", Parts: Parts{Lead: "Sure"}}, "only ask and say take message parts"},
		{"a notice on resolve", Request{Op: "resolve", Parts: Parts{Notice: NoticeGeneric}}, "only ask and say take"},
		{"a detail on a read", Request{Op: "updates", Parts: Parts{Detail: "x"}}, "only ask and say take"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := partFields(Actor{Name: "operator", Role: "operator"}, tc.r)
			if tc.want == "" {
				if err != nil {
					t.Fatalf("refused: %v", err)
				}
				return
			}
			var p *Problem
			if !errors.As(err, &p) || p.Status != 400 || !strings.Contains(p.Message, tc.want) {
				t.Fatalf("err = %v, want a 400 containing %q", err, tc.want)
			}
		})
	}
}

func TestMessageBody(t *testing.T) {
	t.Parallel()
	agent, coordinator := Actor{Name: "a1", Role: "worker"}, Actor{Name: "coordinator", Role: "coordinator"}
	full, over := strings.Repeat("x", MessageRunes), strings.Repeat("x", MessageRunes+1)
	for _, tc := range []struct {
		name string
		a    Actor
		r    Request
		want string // the body, or the refusal's fragment when refused
		ok   bool
	}{
		{"parts are joined", agent, Request{Recipient: "operator", Parts: Parts{Lead: "Drop it?", Detail: "It is unused."}}, "Drop it?\n\nIt is unused.", true},
		{"a body stays", agent, Request{Recipient: "operator", Body: "Done"}, "Done", true},
		{"a whole message at the limit", agent, Request{Recipient: "operator", Body: full}, full, true},
		{"a message to the operator over", agent, Request{Recipient: "operator", Body: over}, "has 4001 characters; the limit is 4000", false},
		{"the operator's own over", op, Request{Recipient: "operator", Body: over}, "the limit is 4000", false},
		{"a note on the thread over", agent, Request{Body: over}, over, true},
		{"a coordinator notice over", coordinator, Request{Recipient: "operator", Body: over}, over, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body, err := messageBody(tc.a, tc.r)
			if tc.ok {
				if err != nil || body != tc.want {
					t.Fatalf("body %q, %v; want %q", body, err, tc.want)
				}
				return
			}
			var p *Problem
			if !errors.As(err, &p) || p.Status != 400 || !strings.Contains(p.Message, tc.want) {
				t.Fatalf("err = %v, want a 400 containing %q", err, tc.want)
			}
		})
	}
}

func TestJoinParts(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		parts Parts
		want  string
	}{
		{Parts{Lead: "Drop it?"}, "Drop it?"},
		{Parts{Lead: "Drop it?", Recommend: "Drop", Detail: "Unused.\n\nSince May.", Next: "engine resolve 7", Notice: NoticeQuestion},
			"Drop it?\n\nRecommend: Drop\n\nUnused.\n\nSince May.\n\nNext: engine resolve 7"},
		{Parts{Lead: " Drop it? ", Detail: "\nUnused.\n", Recommend: " "}, "Drop it?\n\nUnused."},
		{Parts{}, ""},
	} {
		if got := JoinParts(tc.parts); got != tc.want {
			t.Errorf("JoinParts(%+v) = %q, want %q", tc.parts, got, tc.want)
		}
	}
}

func TestPartsOfDerivesALeadFromTheBody(t *testing.T) {
	t.Parallel()
	words := strings.TrimSpace(strings.Repeat("word ", 60)) // 299 characters
	leadOf := func(n int) string { return strings.TrimSpace(strings.Repeat("word ", n)) }
	long := strings.Repeat("x", 300)
	for _, tc := range []struct {
		name, body string
		want       Parts
	}{
		{"one paragraph", "The unit lane is red.", Parts{Lead: "The unit lane is red."}},
		{"several", "The unit lane is red.\n\nIt fails on main too.\n\nSee the log.",
			Parts{Lead: "The unit lane is red.", Detail: "It fails on main too.\n\nSee the log."}},
		{"a wrapped first paragraph", "The unit lane\nis red.\n \nSee the log.", Parts{Lead: "The unit lane is red.", Detail: "See the log."}},
		{"a first paragraph over the limit", words + "\n\nMore.",
			Parts{Lead: leadOf(44) + "…", Detail: "…" + leadOf(16) + "\n\nMore."}},
		{"one word over the limit", long, Parts{Lead: long[:LeadRunes-1] + "…", Detail: "…" + long[LeadRunes-1:]}},
		{"an empty body", "", Parts{}},
		{"a blank body", " \n\n ", Parts{}},
		{"CRLF", "The unit lane is red.\r\n\r\nSee the log.\r\nIt is long.", Parts{Lead: "The unit lane is red.", Detail: "See the log.\nIt is long."}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := PartsOf(Update{Body: tc.body})
			if got != tc.want {
				t.Fatalf("PartsOf(%q)\n got %+v\nwant %+v", tc.body, got, tc.want)
			}
			if n := len([]rune(got.Lead)); n > LeadRunes {
				t.Errorf("the lead has %d characters", n)
			}
		})
	}
}

func TestPartsOfKeepsWrittenPartsAndTheNotice(t *testing.T) {
	t.Parallel()
	written := Parts{Lead: "Drop it?", Detail: "Unused.", Notice: NoticeQuestion}
	if got := PartsOf(Update{Body: JoinParts(written), Parts: written}); got != written {
		t.Errorf("written parts: %+v", got)
	}
	if got := PartsOf(Update{Body: "Done.\n\nAll green.", Parts: Parts{Notice: NoticeRulings}}); got != (Parts{Lead: "Done.", Detail: "All green.", Notice: NoticeRulings}) {
		t.Errorf("a body with a notice: %+v", got)
	}
}

// Parts and the notice kind go through ask and say and come back from
// updates, inbox and overview, from the stored database; an update written
// without them reads back as it did before them.
func TestMessagePartsRoundTripThroughEveryRead(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	task := newTask(t, s, repo.ID, plan.ID)
	approve(t, s, plan)
	worker, _ := dispatch(t, s, task)
	question := Parts{Lead: "Drop the old column?", Recommend: "Drop it", Detail: "Nothing reads it.", Next: "engine resolve", Notice: NoticeQuestion}
	asked := call(t, s, worker, Request{Op: "ask", ID: task.ID, Parts: question}).Updates[0]
	digest := Parts{Lead: "Two rulings.", Detail: "Ruling (risk: review): kept the flag.", Notice: NoticeRulings}
	said := call(t, s, worker, Request{Op: "say", ID: task.ID, Recipient: "operator", Parts: digest}).Updates[0]
	plain := call(t, s, worker, Request{Op: "say", ID: task.ID, Recipient: "operator", Body: "Docs are green."}).Updates[0]
	if asked.Body != JoinParts(question) || said.Body != JoinParts(digest) {
		t.Fatalf("bodies %q, %q", asked.Body, said.Body)
	}
	want := map[int]Parts{asked.ID: question, said.ID: digest, plain.ID: {}}
	reader := Service{Store: reopen(t, s)}
	for _, read := range []Request{{Op: "updates", ID: task.ID}, {Op: "inbox"}, {Op: "overview"}} {
		out, err := reader.Execute(op, read)
		if err != nil {
			t.Fatal(err)
		}
		for id, parts := range want {
			if read.Op != "updates" && id != asked.ID {
				continue // the inbox holds only what asks
			}
			i := slices.IndexFunc(out.Updates, func(u Update) bool { return u.ID == id })
			if i < 0 || out.Updates[i].Parts != parts {
				t.Errorf("%s: update %d has %+v, want %+v", read.Op, id, out.Updates, parts)
			}
		}
	}
	raw, err := json.Marshal(plain)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"lead", "recommend", "detail", "next", "notice"} {
		if _, ok := fields[name]; ok {
			t.Errorf("an update without parts has %q: %s", name, raw)
		}
	}
	var back Update
	if err := json.Unmarshal(raw, &back); err != nil || !reflect.DeepEqual(back.Parts, Parts{}) || back.Body != "Docs are green." {
		t.Errorf("read back %+v, %v", back, err)
	}
}

func TestAMessageRefusedForItsPartsWritesNothing(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	task := newTask(t, s, repo.ID, plan.ID)
	approve(t, s, plan)
	worker, _ := dispatch(t, s, task)
	before := mustSnapshot(t, s)
	reject(t, s, worker, Request{Op: "ask", ID: task.ID, Parts: Parts{Lead: strings.Repeat("x", LeadRunes+1)}}, 400)
	reject(t, s, worker, Request{Op: "say", ID: task.ID, Recipient: "operator", Body: strings.Repeat("x", MessageRunes+1)}, 400)
	reject(t, s, worker, Request{Op: "reply", ReplyTo: 1, Parts: Parts{Lead: "Sure"}}, 400)
	after := mustSnapshot(t, s)
	if len(after.Updates) != len(before.Updates) || after.Items[task.ID].State != "running" {
		t.Fatalf("a refused message wrote: %d updates, task %s", len(after.Updates)-len(before.Updates), after.Items[task.ID].State)
	}
}

// The coordinator's notices are never refused for the length of a part: a
// worker's long detail, lead or next step still is.
func TestACoordinatorNoticeIsNotRefusedForLength(t *testing.T) {
	t.Parallel()
	over := func(n int) string { return strings.Repeat("é", n+1) }
	long := Request{Op: "say", Recipient: "operator", Parts: Parts{Lead: over(LeadRunes), Detail: over(DetailRunes * 4), Next: over(NextRunes)}}
	if err := partFields(Actor{Name: "coordinator", Role: "coordinator"}, long); err != nil {
		t.Errorf("the coordinator's notice was refused: %v", err)
	}
	if err := partFields(Actor{Name: "a1", Role: "worker"}, long); err == nil {
		t.Error("a worker's over-long parts were accepted")
	}
	noLead := Request{Op: "say", Parts: Parts{Detail: "x"}}
	if err := partFields(Actor{Name: "coordinator", Role: "coordinator"}, noLead); err == nil {
		t.Error("a coordinator notice with no lead was accepted")
	}
}
