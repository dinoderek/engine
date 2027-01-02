package control

import (
	"cmp"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// KindInitiative is an item that holds a goal reached through several plans:
// its Body is the brief, and each of its plans points to it (InitiativeLink).
// It is neither a plan nor a task: no one approves, runs or coordinates it.
const KindInitiative = "initiative"

// initiativePrefix begins an initiative's ID.
const initiativePrefix = "n"

// An initiative's states.
const (
	InitiativeOpen   = "open"
	InitiativeClosed = "closed"
)

// The operations on an initiative besides those it shares with plans.
// OpInitiative reads everything about one, OpBrief one brief it had, as of
// the request's version, or the current one; OpFinding records a finding and
// OpFindingClose closes the one the request's After numbers.
const (
	OpInitiative   = "initiative"
	OpBrief        = "initiative-brief"
	OpFinding      = "initiative-finding"
	OpFindingClose = "initiative-finding-close"
)

// BriefWords is the most words a brief holds, FindingMax the most characters
// a finding, a result or a lesson does, and OpenFindings the most findings an
// initiative has open, so that reading it fits one response.
const (
	BriefWords   = 1000
	FindingMax   = 2000
	OpenFindings = 100
)

// Brief is a brief an initiative had from its version Version on.
type Brief struct {
	Version int       `json:"version"`
	Words   int       `json:"words"`
	By      string    `json:"by"`
	At      time.Time `json:"at"`
	Body    string    `json:"body,omitempty"`
}

// InitiativeFinding is something learnt that the initiative should take in.
// It is open until the operator or a session closes it. Item is the plan, task
// or initiative whose session recorded it, if one did.
type InitiativeFinding struct {
	ID         int       `json:"id"`
	Initiative string    `json:"initiative"`
	Text       string    `json:"text"`
	By         string    `json:"by"`
	Item       string    `json:"item,omitempty"`
	At         time.Time `json:"at"`
	Closed     time.Time `json:"closed,omitzero"`
}

// initiativeOps are the operations that may name an initiative. Every other
// one refuses it (initiativeField).
var initiativeOps = []string{"get", "updates", "edit", "say", "reply", "delete", "restore", KindStep,
	OpInitiative, OpBrief, OpLoad, OpOutcomes, OpSearch, OpFinding, OpFindingGet, OpFindingClose, OpFilePut, OpFileGet, OpFileList, OpFileRemove, OpFileRestore,
	OpMeasureAdd, OpMeasureList, OpMeasureTarget, OpSessionOpen, OpSessionClose, OpSessionAttach, OpSessionRestart, OpRound, OpRoundSaved, OpRoundReady,
	OpPage, OpPageEdit, OpRules, OpClose, OpInitiativeReopen, OpAssignmentSpawn, OpAssignmentList}

// initiativeRef matches an initiative's ID, whether or not there is one.
var initiativeRef = regexp.MustCompile(`^` + initiativePrefix + `[0-9]+$`)

// initiativeID reports whether id is an initiative's.
func initiativeID(tx *Tx, id string) bool {
	return strings.HasPrefix(id, initiativePrefix) && tx.item(id).Kind == KindInitiative
}

// namedItems are the items r names, but a plan's link to its initiative. A
// reply is about the item of the update it answers; elsewhere ReplyTo counts
// only for the operator and the coordinator, whose operations may act on it.
func namedItems(tx *Tx, a Actor, r Request) []string {
	ids := slices.Concat([]string{r.Item.Plan}, r.IDs, r.Item.Depends, r.Item.After, r.Waiters, r.Assignment.named())
	if !slices.Contains(foreignIDs, r.Op) {
		ids = append(ids, r.ID)
	}
	if r.Filter != nil {
		ids = append(ids, r.Filter.Plan, r.Filter.Task)
	}
	if r.Incident != nil {
		ids = append(ids, r.Incident.Target)
	}
	if r.ReplyTo != 0 && a.Role != "worker" {
		ids = append(ids, tx.update(r.ReplyTo).Item)
	}
	return ids
}

// initiativeField refuses an operation that names an initiative unless it is
// one of initiativeOps, so that nothing meant for a plan or a task reaches
// one, and holds a session to what it may write: sharedWork in its repository
// (sharedScope), and besides it an initiative's own its rights (ownSession). One
// a session may not read is refused as one there is not (resolveWork), also
// where the ID should be a repository's.
func initiativeField(tx *Tx, a Actor, r Request) error {
	if err := recordFields(r); err != nil {
		return err
	}
	worker, shared := a.Role == "worker", sharedRead(r.Op)
	if worker && (slices.Contains(sharedWork, r.Op) || retries(r)) {
		if err := sharedScope(tx, a, r); err != nil {
			return err
		}
		shared = true
	}
	if own := initiativeSession(tx, a); own.ID != "" && !shared {
		return ownSession(tx, a, own, r)
	}
	shared = shared || r.Op == "say" // a reply names no item
	for _, id := range namedItems(tx, a, r) {
		if worker && initiativeRef.MatchString(id) && !readable(tx, a, id) {
			return problem(403, "%s is outside this execution's scope", id)
		}
		if !initiativeID(tx, id) {
			continue
		}
		if worker && !shared {
			return problem(403, "%s is outside this execution's scope", id)
		}
		if !slices.Contains(initiativeOps, r.Op) {
			return problem(400, "%s is an initiative: %s takes none", id, r.Op)
		}
	}
	return nil
}

// theInitiative is the initiative r names.
func theInitiative(tx *Tx, a Actor, r Request) (Item, error) {
	if r.ID != "" && !readable(tx, a, r.ID) {
		return Item{}, problem(403, "%s is outside this execution's scope", r.ID)
	}
	item, ok := tx.Item(r.ID)
	if !ok || item.Kind != KindInitiative {
		return Item{}, problem(404, "unknown initiative %s", r.ID)
	}
	return item, nil
}

// initiative runs an operation of its own on the initiative r names.
func (s Service) initiative(tx *Tx, a Actor, r Request) (Response, error) {
	if as, ok := tx.Assignment(r.ID); ok && s.Delegation && slices.Contains(fileOps, r.Op) {
		return s.assignmentFile(tx, a, r, as)
	}
	item, err := theInitiative(tx, a, r)
	if err != nil {
		return Response{}, err
	}
	switch r.Op {
	case OpInitiative:
		reads := reachOf(tx, a)
		out := s.showInitiative(tx, item, r.RecordAfter, reads)
		if !reads.all && reads.initiative != item.ID {
			out.Initiative.Session = nil // it quotes the conversation
		}
		if !reads.all && reads.session != item.ID {
			// It may name a conversation and a directory of the operator's, and
			// where that conversation is open.
			out.Initiative.Kept, out.Initiative.Round, out.Initiative.Planning = nil, nil, nil
		}
		return out, nil
	case OpBrief:
		return briefOf(tx, item, r.Version)
	case OpLoad:
		return loadInitiative(tx, item, r), nil
	case OpOutcomes:
		return outcomesOf(tx, item), nil
	}
	if item.Deleted != nil {
		return Response{}, problem(409, "%s is deleted", item.ID)
	}
	if !slices.Contains(closedReads, r.Op) && r.Op != OpInitiativeReopen {
		if err := stillOpen(item); err != nil {
			return Response{}, err
		}
	}
	switch r.Op {
	case OpPage, OpPageEdit, OpRules, OpClose, OpInitiativeReopen:
		return s.upkeepOp(tx, a, item, r)
	case OpFilePut, OpFileGet, OpFileList, OpFileRemove, OpFileRestore:
		return s.initiativeFile(tx, a, r)
	case OpMeasureAdd, OpMeasureList, OpMeasureTarget:
		return s.measurement(tx, a, r)
	case OpSearch:
		return s.searchInitiative(tx, item, *r.Search)
	case OpFindingGet:
		return readFinding(tx, item, r.After)
	case OpFindingClose:
		return s.closeFinding(tx, a, item, r.After)
	case OpRound, OpRoundSaved, OpRoundReady:
		return s.roundOp(tx, a, item, r)
	default:
		return s.addFinding(tx, a, item, r.Body)
	}
}

// createInitiative stores a new, open initiative with the brief it is given.
func (s Service) createInitiative(tx *Tx, a Actor, r Request) (Response, error) {
	if err := manages(a); err != nil {
		return Response{}, err
	}
	item := Item{Kind: KindInitiative, Repo: r.Item.Repo, Title: r.Item.Title, Body: r.Item.Body, Word: r.Item.Word}
	given := r.Item
	given.Depends, given.After = nil, nil // an empty list says nothing
	if !reflect.DeepEqual(given, item) || len(r.Item.Depends)+len(r.Item.After) > 0 || r.PinReason != "" {
		return Response{}, problem(400, "an initiative takes a repository, a word, a title and a brief")
	}
	if item.Word != "" && !wordPattern.MatchString(item.Word) {
		return Response{}, problem(400, "invalid naming fields: word must be 2–16 lowercase letters or digits")
	}
	if repo := tx.item(item.Repo); repo.Kind != "repo" {
		return Response{}, problem(400, "unknown repository")
	}
	if err := briefFits(item.Body); err != nil {
		return Response{}, err
	}
	item.ID, item.Version, item.State = tx.NextID(initiativePrefix), 1, InitiativeOpen
	tx.PutItem(item)
	if item.Body != "" {
		s.keepBrief(tx, a, item)
	}
	tx.AppendUpdate(a, Request{ID: item.ID}, "created", item.Title, s.now())
	return Response{Item: &item}, nil
}

// editInitiative changes an initiative's title or the host of its session, or
// replaces its brief, which takes the version it was read at. Every brief it
// had stays readable.
func (s Service) editInitiative(tx *Tx, a Actor, r Request, old Item) (Response, error) {
	if err := manages(a); err != nil {
		return Response{}, err
	}
	want := Item{Kind: r.Item.Kind, Title: r.Item.Title, Body: r.Item.Body, Host: r.Item.Host}
	if len(r.Set) == 0 || slices.ContainsFunc(r.Set, func(f string) bool { return f != "title" && f != "body" && f != fieldHost }) ||
		r.PinReason != "" || !reflect.DeepEqual(r.Item, want) {
		return Response{}, problem(400, "an edit of an initiative sets its title, its host or its body, the brief")
	}
	if old.Deleted != nil {
		return Response{}, problem(409, "%s is deleted", old.ID)
	}
	if err := stillOpen(old); err != nil {
		return Response{}, err
	}
	if err := editVersion(a, r, old); err != nil {
		return Response{}, err
	}
	want = editedFields(r, old)
	if strings.TrimSpace(want.Title) == "" {
		return Response{}, problem(400, "title is required")
	}
	if err := briefFits(want.Body); err != nil {
		return Response{}, err
	}
	item, replaced := old, want.Body != old.Body
	item.Title, item.Body = want.Title, want.Body
	if slices.Contains(r.Set, fieldHost) {
		if err := s.sessionHost(want.Host); err != nil {
			return Response{}, err
		}
		item.Host = want.Host
	}
	item.Version++
	tx.PutItem(item)
	text := item.Title
	if item.Host != old.Host {
		text = "host: " + cmp.Or(item.Host, "the default")
	}
	if replaced {
		words := s.keepBrief(tx, a, item)
		text = fmt.Sprintf("brief replaced: %d words (version %d)", words, item.Version)
	}
	tx.AppendUpdate(a, Request{ID: item.ID}, "edited", text, s.now())
	return Response{Item: &item}, nil
}

func briefFits(body string) error {
	if n := len(strings.Fields(body)); n > BriefWords {
		return problem(400, "the brief has %d words: at most %d fit", n, BriefWords)
	}
	return nil
}

// keepBrief stores the brief item now has, and returns its length in words.
func (s Service) keepBrief(tx *Tx, a Actor, item Item) int {
	b := Brief{Version: item.Version, Words: len(strings.Fields(item.Body)), By: a.Name, At: s.now(), Body: item.Body}
	tx.PutBrief(item.ID, b)
	return b.Words
}

// briefOf is the brief item had at version, or, for 0, has now.
func briefOf(tx *Tx, item Item, version int) (Response, error) {
	if version < 0 || version > item.Version {
		return Response{}, problem(400, "%s is at version %d", item.ID, item.Version)
	}
	if version == 0 {
		version = item.Version
	}
	b, ok := tx.BriefAt(item.ID, version)
	if !ok {
		return Response{}, problem(404, "%s had no brief at version %d", item.ID, version)
	}
	return Response{Initiative: &InitiativeView{Item: item, Brief: &b, Briefs: tx.Briefs(item.ID)}}, nil
}

// remark is text trimmed: what of one line or paragraph, not over FindingMax.
func remark(what, text string) (string, error) {
	text = strings.TrimSpace(text)
	if n := utf8.RuneCountInString(text); n > FindingMax {
		return "", problem(400, "%s has %d characters: at most %d fit", what, n, FindingMax)
	}
	return text, nil
}

func (s Service) addFinding(tx *Tx, a Actor, item Item, text string) (Response, error) {
	text, err := remark("a finding", text)
	if err != nil {
		return Response{}, err
	}
	if text == "" {
		return Response{}, problem(400, "a finding says what was found")
	}
	if len(tx.OpenFindingsOf(item.ID)) >= OpenFindings {
		return Response{}, problem(409, "%s has %d open findings: close some first", item.ID, OpenFindings)
	}
	f := InitiativeFinding{Initiative: item.ID, Text: text, By: a.Name, At: s.now()}
	if a.Role == "worker" {
		f.Item = executionOwner(tx, a).ID
	}
	f = tx.AddInitiativeFinding(f)
	tx.AppendUpdate(a, Request{ID: item.ID}, "finding", fmt.Sprintf("finding %d: %s", f.ID, text), s.now())
	return Response{Initiative: &InitiativeView{Item: *slim(item), Findings: []InitiativeFinding{f}}}, nil
}

func (s Service) closeFinding(tx *Tx, a Actor, item Item, id int) (Response, error) {
	if err := manages(a); err != nil {
		return Response{}, err
	}
	f, ok := tx.InitiativeFinding(id)
	switch {
	case !ok || f.Initiative != item.ID:
		return Response{}, problem(404, "%s has no finding %d", item.ID, id)
	case !f.Closed.IsZero():
		return Response{}, problem(409, "finding %d is already closed", id)
	}
	f.Closed = s.now()
	tx.PutInitiativeFinding(f)
	tx.AppendUpdate(a, Request{ID: item.ID}, "finding-closed", fmt.Sprintf("finding %d closed", id), s.now())
	return Response{Initiative: &InitiativeView{Item: *slim(item), Findings: []InitiativeFinding{f}}}, nil
}

// deleteInitiative marks item deleted. Its plans keep their place in it,
// which counts for nothing while it is deleted (linkOf), so its restore links
// them again.
func (c *changing) deleteInitiative(item Item, d Deletion) {
	item.Deleted = &d
	c.put(item, "deleted", because("deleted", d.Why))
	c.s.endRounds(c.tx, item.ID, "the initiative was deleted")
	notes := c.plansStay(item, "Its plans stay, linked to no initiative: %s.")
	if k, ok := c.tx.KeptSession(item.ID); ok && k.Open {
		c.s.closeKept(c.tx, c.a, k, "closed: the initiative was deleted")
		notes = append(notes, "Its session closes.")
	}
	c.set(item.ID, "deleted", notes...)
}

func (c *changing) restoreInitiative(item Item, why string) {
	item.Deleted = nil
	c.put(item, "restored", because("restored", why))
	notes := c.plansStay(item, "Its plans are linked to it again: %s.")
	if u := c.tx.upkeep(item.ID); u.Path != "" && item.State == InitiativeOpen {
		if err := pathFree(c.tx, item, u.Path); err != nil {
			u.Path = ""
			c.tx.putUpkeep(item.ID, u)
			notes = append(notes, "Its page has no path now: "+err.Error()+".")
		}
	}
	if open := openPlans(c.tx, item); len(open) > 0 && item.State == InitiativeClosed {
		notes = append(notes, "It is closed, yet plans of it are open, reopened while it was deleted: "+strings.Join(open, "; ")+".")
	}
	c.set(item.ID, "restored", notes...)
}

// plansStay is note about item's plans, when it has any.
func (c *changing) plansStay(item Item, note string) []string {
	var ids []string
	for _, p := range c.tx.PlansOfInitiative(item.ID) {
		ids = append(ids, p.ID)
	}
	if len(ids) == 0 {
		return nil
	}
	return []string{fmt.Sprintf(note, strings.Join(ids, ", "))}
}
