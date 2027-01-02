package control

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// OpRules records what a session says of an initiative's lasting rules.
// OpClose closes an initiative, and OpInitiativeReopen opens it again.
const (
	OpRules            = "initiative-rules"
	OpClose            = "initiative-close"
	OpInitiativeReopen = "initiative-reopen"
)

// LastingRules is the statement that every lasting rule the initiative led to
// is in the permanent docs, and where. Ended are the plans that had ended
// then, each with its version: one that ended since may have brought more.
type LastingRules struct {
	Text  string         `json:"text"`
	By    string         `json:"by"`
	At    time.Time      `json:"at"`
	Ended map[string]int `json:"ended,omitempty"`
}

// Closing is an initiative's last close. Spite is what stood in its way, and
// Removal the one-shot plan that removes the page, if it had one.
type Closing struct {
	By      string    `json:"by"`
	At      time.Time `json:"at"`
	Spite   []string  `json:"spite,omitempty"`
	Removal string    `json:"removal,omitempty"`
}

// closedReads are the operations a closed initiative still answers: every
// record stays readable, and none changes until it is open again.
var closedReads = []string{OpInitiative, OpBrief, OpLoad, OpOutcomes, OpPage, OpFileGet, OpFileList, OpFileSuperseded, OpMeasureList, OpSearch, OpFindingGet}

// stillOpen refuses a change to the initiative item once it is closed.
func stillOpen(item Item) error {
	if item.State != InitiativeClosed {
		return nil
	}
	return problem(409, "%s is closed: open it again with engine initiative reopen %s", item.ID, item.ID)
}

// workable refuses to open plan, or work in it, while its initiative is
// closed: its end would start no round and write no page.
func workable(tx *Tx, plan Item) error {
	if link := linkOf(tx, plan); link != nil {
		return stillOpen(tx.item(link.ID))
	}
	return nil
}

// changeField refuses a page's change and a close's consent on any other
// operation, and them without one.
func changeField(r Request) error {
	if (r.Change != nil) != (r.Op == OpPageEdit || r.Op == OpClose) {
		return problem(400, "only an initiative's page edit and close take a change, and each takes one")
	}
	return nil
}

// upkeepOp runs an operation on the page, the rules or the close of item.
func (s Service) upkeepOp(tx *Tx, a Actor, item Item, r Request) (Response, error) {
	switch r.Op {
	case OpPage:
		return readPage(tx, item, r.Version)
	case OpPageEdit:
		return s.editPage(tx, a, item, r.Version, *r.Change)
	case OpRules:
		return s.sayRules(tx, a, item, r.Body)
	case OpClose:
		return s.closeInitiative(tx, a, item, *r.Change)
	default:
		return s.reopenInitiative(tx, a, item)
	}
}

func (s Service) sayRules(tx *Tx, a Actor, item Item, text string) (Response, error) {
	if err := manages(a); err != nil {
		return Response{}, err
	}
	text, err := remark("the statement", text)
	if err != nil {
		return Response{}, err
	}
	if text == "" {
		return Response{}, problem(400, "say where in the permanent docs each lasting rule is, or that there is none")
	}
	u := tx.upkeep(item.ID)
	u.Rules = &LastingRules{Text: text, By: a.Name, At: s.now(), Ended: endedPlans(tx, item.ID)}
	tx.putUpkeep(item.ID, u)
	tx.AppendUpdate(a, Request{ID: item.ID}, "rules", "lasting rules in the permanent docs: "+text, s.now())
	return Response{Initiative: &InitiativeView{Item: *slim(item), Rules: u.Rules}}, nil
}

// endedPlans are the plans of initiative that ended, each with its version.
func endedPlans(tx *Tx, initiative string) map[string]int {
	out := map[string]int{}
	for _, p := range tx.PlansOfInitiative(initiative) {
		if ended(p) {
			out[p.ID] = p.Version
		}
	}
	return out
}

// openPlans says of each plan of the initiative item that is open, and no
// idea, what to do about it.
func openPlans(tx *Tx, item Item) []string {
	var open []string
	for _, p := range tx.PlansOfInitiative(item.ID) {
		if !Closed(p.State) && !isIdea(tx, p) {
			open = append(open, fmt.Sprintf("%s is open (%s): finish it, or drop it with engine drop %s", WorkName(tx.item(item.Repo), p), p.State, p.ID))
		}
	}
	return open
}

// inTheWay is what stands in the way of closing the initiative item: the
// plans that are open, which nothing overrides, and the rest, which the
// operator may.
func inTheWay(tx *Tx, item Item, rules *LastingRules) (open, rest []string) {
	open, rest = openPlans(tx, item), lacking(tx, item)
	if found := tx.OpenFindingsOf(item.ID); len(found) > 0 {
		var ids []string
		for _, f := range found {
			ids = append(ids, fmt.Sprint(f.ID))
		}
		rest = append(rest, fmt.Sprintf("findings still open: %s", strings.Join(ids, ", ")))
	}
	if rules == nil {
		return open, append(rest, "no one has said that every lasting rule is in the permanent docs (engine initiative rules "+item.ID+")")
	}
	var since []string
	for id, version := range endedPlans(tx, item.ID) {
		if rules.Ended[id] != version {
			since = append(since, id)
		}
	}
	if len(since) > 0 {
		slices.SortFunc(since, func(a, b string) int { return Number(a) - Number(b) })
		rest = append(rest, fmt.Sprintf("the lasting rules were last spoken of before %s ended (engine initiative rules %s)", strings.Join(since, ", "), item.ID))
	}
	return open, rest
}

// closeInitiative closes item, or refuses and lists what stands in the way. It
// ends the session and what stands of its rounds, and has a one-shot wait for
// the operator's approval to remove the page.
func (s Service) closeInitiative(tx *Tx, a Actor, item Item, change InitiativeChange) (Response, error) {
	if err := operator(a); err != nil {
		return Response{}, err
	}
	if change.Path != nil || change.Text != nil {
		return Response{}, problem(400, "a close changes no page")
	}
	u := tx.upkeep(item.ID)
	open, rest := inTheWay(tx, item, u.Rules)
	if len(open) > 0 || len(rest) > 0 && !change.Yes {
		text := item.ID + " stays open. In the way:\n   " + strings.Join(slices.Concat(open, rest), "\n   ")
		if u.Rules != nil {
			text += "\n" + u.Rules.By + " says of the lasting rules: " + u.Rules.Text
		}
		if len(open) == 0 {
			text += "\nClose it all the same with --yes."
		}
		return Response{}, problem(409, "%s", text)
	}
	closing := Closing{By: a.Name, At: s.now(), Spite: rest}
	item.State = InitiativeClosed
	item.Version++
	tx.PutItem(item)
	s.checkPlanning(tx, a, item.ID)
	s.endRounds(tx, item.ID, "the initiative was closed")
	var notes []string
	if k, ok := tx.KeptSession(item.ID); ok && k.Open {
		s.closeKept(tx, a, k, "closed: the initiative was closed")
		notes = append(notes, "Its session closes.")
	}
	if page := tx.pageOf(item.ID); page.Kept() {
		plan, err := s.removePage(tx, a, item, page.Path)
		if err != nil {
			return Response{}, err
		}
		closing.Removal = plan.ID
		notes = append(notes, fmt.Sprintf("Its page %s goes once you approve and run %s: engine plan approve %s, then engine run %s.", page.Path, WorkName(tx.item(plan.Repo), plan), plan.ID, plan.ID))
	}
	u.Closed = &closing
	tx.putUpkeep(item.ID, u)
	text := "closed"
	if len(rest) > 0 {
		text = "closed in spite of:\n" + strings.Join(rest, "\n")
	}
	tx.AppendUpdate(a, Request{ID: item.ID}, "closed", strings.Join(append([]string{text}, notes...), "\n"), closing.At)
	return s.shownWith(tx, item, notes), nil
}

func (s Service) shownWith(tx *Tx, item Item, notes []string) Response {
	out := s.showInitiative(tx, item, nil, everything)
	out.Initiative.Notes = notes
	return out
}

// removalCard is the card of the one-shot that removes the page at a path.
const removalCard = `## Outcome

%[1]s is gone from the default branch, with every link to it. The work it told people about has ended.

## Decided

- Read the file's history first. If anyone changed it who was not writing the page itself, quote what they changed in the PR body before removing it, so that nothing of theirs is lost unseen.
- If the file is gone already, remove only what still links to it.

## Tests

- No file of the repository links to %[1]s, and the repository's gates pass.
`

// removePage creates the one-shot that removes item's page at path. Unlike
// one of the operator's own (do), it waits for their approval.
func (s Service) removePage(tx *Tx, a Actor, item Item, path string) (Item, error) {
	card := Item{Repo: item.Repo, Word: "unpage", Title: "Remove " + path}
	card.Kind, card.Body = "plan", "One-shot. Follow the task card and the repository's rules."
	card.Delivery = DeliveryTask
	made, err := s.create(tx, a, Request{Item: card})
	if err != nil {
		return Item{}, err
	}
	plan := *made.Item
	card.Kind, card.Body, card.Plan, card.Tier, card.Delivery = "task", fmt.Sprintf(removalCard, path), plan.ID, "light", ""
	if _, err = s.create(tx, a, Request{Item: card}); err != nil {
		return Item{}, err
	}
	plan.OneShot = true
	tx.PutItem(plan)
	return plan, nil
}

// reopenInitiative undoes item's close: it is open again, and the one-shot
// that was to remove its page is dropped, unless it was approved. Its session
// stays closed until the operator opens it.
func (s Service) reopenInitiative(tx *Tx, a Actor, item Item) (Response, error) {
	if err := operator(a); err != nil {
		return Response{}, err
	}
	if item.State != InitiativeClosed {
		return Response{}, problem(409, "%s is %s, not closed", item.ID, item.State)
	}
	u := tx.upkeep(item.ID)
	if u.Path != "" {
		if err := pathFree(tx, item, u.Path); err != nil {
			return Response{}, err
		}
	}
	item.State = InitiativeOpen
	item.Version++
	tx.PutItem(item)
	notes := []string{"Its session opens with engine initiative session open " + item.ID + "."}
	if c := u.Closed; c != nil && c.Removal != "" {
		note, err := s.keepPage(tx, a, tx.item(c.Removal), u.Path)
		if err != nil {
			return Response{}, err
		}
		notes = append(notes, note)
	}
	u.Closed = nil
	tx.putUpkeep(item.ID, u)
	tx.AppendUpdate(a, Request{ID: item.ID}, "reopened", strings.Join(append([]string{"open again"}, notes...), "\n"), s.now())
	return s.shownWith(tx, item, notes), nil
}

// keepPage drops plan, which was to remove the page at path, when no one
// approved it, and says what becomes of the page.
func (s Service) keepPage(tx *Tx, a Actor, plan Item, path string) (string, error) {
	switch {
	case plan.State == "done":
		return fmt.Sprintf("%s removed %s: the next plan's last task writes it again.", plan.ID, path), nil
	case plan.State == StateCancelled || plan.Deleted != nil || plan.Dropped != nil:
		return fmt.Sprintf("%s stays: %s, which was to remove it, is dropped.", path, plan.ID), nil
	case plan.ApprovedVersion != 0:
		return fmt.Sprintf("%s was approved and still removes %s: engine drop %s keeps the page.", plan.ID, path, plan.ID), nil
	}
	_, err := s.drop(tx, a, Request{Op: "drop", ID: plan.ID, Body: "the initiative is open again"})
	return fmt.Sprintf("%s stays: %s, which was to remove it, is dropped.", path, plan.ID), err
}
