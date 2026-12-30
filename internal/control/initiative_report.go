package control

import (
	"cmp"
	"fmt"
	"slices"
	"time"
)

// OpInitiatives is every initiative not deleted, as a list shows them.
const OpInitiatives = "initiative-list"

// InitiativeRef names an initiative where a report shows it.
type InitiativeRef struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Title string `json:"title"`
}

// refOf names the initiative of plan, nil when it has none or a deleted one.
func refOf(tx *Tx, plan Item) *InitiativeRef {
	link := linkOf(tx, plan)
	if link == nil {
		return nil
	}
	return refTo(tx, tx.item(link.ID))
}

func refTo(tx *Tx, in Item) *InitiativeRef {
	return &InitiativeRef{ID: in.ID, Name: WorkName(tx.item(in.Repo), in), Title: Summary(in.Title)}
}

// PlanGroup is what a report lists together: the plans of an initiative, or
// one plan that has none.
type PlanGroup[T any] struct {
	Initiative *InitiativeRef
	Plans      []T
}

// GroupPlans puts the plans of each initiative together, where its first one
// stands, and keeps every other plan where it is.
func GroupPlans[T any](plans []T, of func(T) *InitiativeRef) []PlanGroup[T] {
	var out []PlanGroup[T]
	at := map[string]int{}
	for _, p := range plans {
		in := of(p)
		if in != nil {
			if i, ok := at[in.ID]; ok {
				out[i].Plans = append(out[i].Plans, p)
				continue
			}
			at[in.ID] = len(out)
		}
		out = append(out, PlanGroup[T]{Initiative: in, Plans: []T{p}})
	}
	return out
}

// InInitiative and the one below are what GroupPlans reads of each report.
func (p SummaryPlan) InInitiative() *InitiativeRef { return p.Initiative }

func (w ProgressWork) InInitiative() *InitiativeRef { return w.Initiative }

// WaitingRound is a round that waits for the operator (RoundCall). No report
// counts it as a question or as stuck.
type WaitingRound struct {
	Initiative InitiativeRef `json:"initiative"`
	Number     int           `json:"number"`
	// Kind is the RoundCall's, and Since when it began to hold.
	Kind  string    `json:"kind"`
	Since time.Time `json:"since"`
	Text  string    `json:"text"`
	Next  string    `json:"next"`
}

// waitingRounds are the calls of rounds on the operator, for a report: one for
// each round, though its session both waits and is late.
func (t *Tx) waitingRounds(now time.Time) []WaitingRound {
	out := []WaitingRound{}
	for _, c := range t.RoundCalls(now) {
		r := c.Round
		w := WaitingRound{Initiative: InitiativeRef{ID: r.Initiative, Name: c.Name, Title: c.Title}, Number: r.Number, Kind: c.Kind, Next: "engine attach " + r.Initiative}
		if c.Session == "" {
			w.Next = "engine initiative session open " + r.Initiative
		}
		switch c.Kind {
		case RoundInvites:
			what := "The next step"
			if r.Kind == RoundReview {
				what = "A re-evaluation"
			}
			w.Since, w.Text = r.Ready, what+" is ready: "+Summary(r.Summary)
		case RoundAsks:
			w.Since, w.Text = r.PromptAt, "Its session waits for "+Summary(r.Prompt)
		default:
			w.Since, w.Text = r.Due, fmt.Sprintf("Round %d is late: it was due %s", r.Number, r.Due.UTC().Format("02 Jan 15:04 UTC"))
		}
		if n := len(out); n > 0 && out[n-1].Initiative.ID == r.Initiative && out[n-1].Number == r.Number {
			out[n-1].Text += ". " + w.Text
			continue
		}
		out = append(out, w)
	}
	return out
}

// InitiativeRow is one initiative in the list of them.
type InitiativeRow struct {
	InitiativeRef
	Repo  string `json:"repo"`
	State string `json:"state"`
	// Running are the names of its plans with a session open. Plans counts
	// those it has, less the dropped, Done the finished ones, and Ideas its ideas.
	Running []string `json:"running"`
	Plans   int      `json:"plans"`
	Done    int      `json:"done"`
	Ideas   int      `json:"ideas"`
	// Round is its last round.
	Round *Round `json:"round,omitempty"`
	// Moved is when it, one of its plans or a task of one last changed.
	Moved time.Time `json:"moved,omitzero"`
}

// listInitiatives lists the open initiatives and then the closed ones, the
// last to move first.
func (s Service) listInitiatives(tx *Tx, a Actor) (Response, error) {
	if err := operator(a); err != nil {
		return Response{}, err
	}
	rows := []InitiativeRow{}
	var open []Item
	for _, in := range tx.ItemsByKindUnder(KindInitiative, "") {
		row := InitiativeRow{InitiativeRef: *refTo(tx, in), Repo: tx.item(in.Repo).Slug, State: in.State, Running: []string{}}
		row.Title = in.Title
		open = append(open, row.readPlans(tx, in)...)
		if r := tx.round(in.ID); r.Number > 0 {
			row.Round = &r
		}
		rows = append(rows, row)
	}
	for _, p := range s.unfinished(tx, open, everything).Running {
		i := slices.IndexFunc(rows, func(row InitiativeRow) bool { return row.ID == p.Initiative.ID })
		rows[i].Running = append(rows[i].Running, p.Name)
	}
	slices.SortStableFunc(rows, func(x, y InitiativeRow) int {
		return cmp.Or(cmp.Compare(rank(x.State != InitiativeOpen), rank(y.State != InitiativeOpen)), y.Moved.Compare(x.Moved))
	})
	return Response{Initiatives: rows}, tx.Err()
}

// readPlans counts the plans of in, and returns the unfinished ones.
func (row *InitiativeRow) readPlans(tx *Tx, in Item) []Item {
	ids := []string{in.ID}
	var open []Item
	for _, p := range tx.PlansOfInitiative(in.ID) {
		ids = append(ids, p.ID)
		switch {
		case isIdea(tx, p):
			row.Ideas++
			continue
		case p.State == StateCancelled:
			continue
		case p.State == "done":
			row.Done++
		default:
			open = append(open, p)
		}
		row.Plans++
	}
	last := 0
	for _, seen := range tx.PlanActivity(ids) {
		last = max(last, seen[1])
	}
	row.Moved = tx.update(last).At
	return open
}
