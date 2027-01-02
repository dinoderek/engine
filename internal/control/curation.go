package control

import (
	"fmt"
	"time"
)

// The operations that mark a version of a file as superseded by another file,
// undo such a mark, and read every mark an initiative ever had.
const (
	OpFileSupersede   = "initiative-file-supersede"
	OpFileUnsupersede = "initiative-file-unsupersede"
	OpFileSuperseded  = "initiative-file-superseded"
)

// The kinds of a SourceRef.
const (
	SourceBrief    = "brief"
	SourceDocument = "document"
)

// SourceRef points to one saved version of an initiative's brief or of one of
// its files. Only these three fields are stored.
type SourceRef struct {
	Kind string `json:"kind"`
	// Name is a file's.
	Name    string `json:"name,omitempty"`
	Version int    `json:"version,omitempty"`
	// Latest is, as it is read, the version the source has now.
	Latest int `json:"latest,omitempty"`
	// Hidden is, as it is read, a hidden file, whose name and version are left out.
	Hidden bool `json:"hidden,omitempty"`
}

// Resolution is how a finding was closed: by whom, why if they said so, and the
// source that now holds what it found, if they named one. A finding closed
// before closes kept one has none.
type Resolution struct {
	By       string     `json:"by,omitempty"`
	Item     string     `json:"item,omitempty"`
	Why      string     `json:"why,omitempty"`
	Evidence *SourceRef `json:"evidence,omitempty"`
}

// SupersedeRequest marks the file and the version that the request names as
// superseded by version WithVersion of the file With, each its latest. To undo
// a mark it takes the mark's number.
type SupersedeRequest struct {
	With        string `json:"with,omitempty"`
	WithVersion int    `json:"with_version,omitempty"`
	Mark        int    `json:"mark,omitempty"`
	Why         string `json:"why"`
}

// What a mark does now. Only a MarkCurrent one guides a search or the index: an
// outdated one is about a version that has a later one, a lapsed one has a file
// that is hidden, and comes back with it.
const (
	MarkCurrent  = "current"
	MarkOutdated = "outdated"
	MarkLapsed   = "lapsed"
	MarkUndone   = "undone"
)

// Supersession is a mark that version Version of the file Name is superseded by
// the file With, which was at WithVersion. An undone one is kept.
type Supersession struct {
	ID          int       `json:"id"`
	Name        string    `json:"name,omitempty"`
	Version     int       `json:"version,omitempty"`
	With        string    `json:"with,omitempty"`
	WithVersion int       `json:"with_version,omitempty"`
	Why         string    `json:"why"`
	By          string    `json:"by"`
	Item        string    `json:"item,omitempty"`
	At          time.Time `json:"at"`
	Undone      *Undoing  `json:"undone,omitempty"`
	// State is, as it is read, one of the Mark states. The name and version of
	// a hidden file are left out.
	State string `json:"state,omitempty"`
}

// Undoing is who undid a mark, and why.
type Undoing struct {
	Why  string    `json:"why"`
	By   string    `json:"by"`
	Item string    `json:"item,omitempty"`
	At   time.Time `json:"at"`
}

// Replacement is what a superseded version of a file is labelled with: its mark
// and the file to read instead, at the version that the mark was made for and
// the one it has now.
type Replacement struct {
	Mark    int    `json:"mark"`
	Name    string `json:"name"`
	Version int    `json:"version"`
	Latest  int    `json:"latest"`
	// Final is the file at the end of the chain, when Name is superseded too.
	Final        string `json:"final,omitempty"`
	FinalVersion int    `json:"final_version,omitempty"`
	// Why and By are in a file's own reads only.
	Why string `json:"why,omitempty"`
	By  string `json:"by,omitempty"`
}

// curationFields refuses what curation takes on any other operation, and a
// mark's without it.
func curationFields(r Request) error {
	if (r.Supersede != nil) != (r.Op == OpFileSupersede || r.Op == OpFileUnsupersede) {
		return problem(400, "%s and %s take a supersession, and no other operation does", OpFileSupersede, OpFileUnsupersede)
	}
	if r.Resolution != nil && r.Op != OpFindingClose {
		return problem(400, "only %s takes a resolution", OpFindingClose)
	}
	return nil
}

// closeFinding closes finding id of item with what resolves it, which may be
// nothing.
func (s Service) closeFinding(tx *Tx, a Actor, item Item, r Request) (Response, error) {
	if err := manages(a); err != nil {
		return Response{}, err
	}
	id := r.After
	f, ok := tx.InitiativeFinding(id)
	switch {
	case !ok || f.Initiative != item.ID:
		return Response{}, problem(404, "%s has no finding %d", item.ID, id)
	case !f.Closed.IsZero():
		return Response{}, problem(409, "finding %d is already closed", id)
	}
	var given Resolution
	if r.Resolution != nil {
		given = *r.Resolution
	}
	if given.By != "" || given.Item != "" {
		return Response{}, problem(400, "the server sets who closes a finding")
	}
	why, err := remark("why a finding is closed", given.Why)
	if err != nil {
		return Response{}, err
	}
	kept, err := tx.savedSource(item, given.Evidence)
	if err != nil {
		return Response{}, err
	}
	f.Closed = s.now()
	f.Resolution = &Resolution{By: a.Name, Item: sessionItem(tx, a), Why: why, Evidence: kept}
	tx.PutInitiativeFinding(f)
	tx.AppendUpdate(a, Request{ID: item.ID}, "finding-closed", closedText(f), s.now())
	return Response{Initiative: &InitiativeView{Item: *slim(item), Findings: []InitiativeFinding{tx.resolved(item, f)}}}, nil
}

// closedText is the update about f's close. An update is read as it was
// written for as long as there is one, so it names no file: that may be hidden
// later, and the finding names it only while it is not.
func closedText(f InitiativeFinding) string {
	text := fmt.Sprintf("finding %d closed", f.ID)
	if e := f.Resolution.Evidence; e != nil && e.Kind == SourceBrief {
		text += fmt.Sprintf(", with brief version %d as evidence", e.Version)
	} else if e != nil {
		text += ", with a file as evidence"
	}
	return text + colon(f.Resolution.Why)
}

func colon(why string) string {
	if why == "" {
		return ""
	}
	return ": " + why
}

// sessionItem is the item whose session a is, "" for the operator.
func sessionItem(tx *Tx, a Actor) string {
	if a.Role != "worker" {
		return ""
	}
	return executionOwner(tx, a).ID
}

// savedSource is ref as it is stored, once it points to a brief that was saved
// or to a version of a visible file. The brief of a later version of in is the
// one that was saved last before it.
func (t *Tx) savedSource(in Item, ref *SourceRef) (*SourceRef, error) {
	if ref == nil {
		return nil, nil
	}
	if ref.Version < 1 || ref.Latest != 0 || ref.Hidden || (ref.Kind == SourceBrief) != (ref.Name == "") {
		return nil, problem(400, "evidence is a version of the brief, or a file's name and version")
	}
	kept := SourceRef{Kind: ref.Kind, Name: ref.Name, Version: ref.Version}
	switch ref.Kind {
	case SourceBrief:
		b, ok := t.BriefAt(in.ID, ref.Version)
		if !ok || b.Body == "" || ref.Version > in.Version {
			return nil, problem(404, "%s had no brief at version %d", in.ID, ref.Version)
		}
		kept.Version = b.Version
	case SourceDocument:
		if f, hidden := t.initiativeFile(in.ID, ref.Name, ref.Version); hidden || f.Version == 0 {
			return nil, problem(404, "no such file or version %q", ref.Name)
		}
	default:
		return nil, problem(400, "evidence is a %s or a %s", SourceBrief, SourceDocument)
	}
	return &kept, nil
}

// resolved is f as a read shows it: with where its evidence stands now.
func (t *Tx) resolved(in Item, f InitiativeFinding) InitiativeFinding {
	if f.Resolution == nil || f.Resolution.Evidence == nil {
		return f
	}
	r, e := *f.Resolution, *f.Resolution.Evidence
	if e.Kind == SourceBrief {
		b, _ := t.BriefAt(in.ID, in.Version)
		e.Latest = b.Version
	} else if latest, hidden := t.initiativeFile(in.ID, e.Name, 0); hidden {
		e = SourceRef{Kind: e.Kind, Hidden: true}
	} else {
		e.Latest = latest.Version
	}
	r.Evidence, f.Resolution = &e, &r
	return f
}

// curate marks a file superseded, or undoes a mark.
func (s Service) curate(tx *Tx, a Actor, r Request) (Response, error) {
	if err := manages(a); err != nil {
		return Response{}, err
	}
	why, err := remark("the reason", r.Supersede.Why)
	if err != nil {
		return Response{}, err
	}
	if why == "" {
		return Response{}, problem(400, "a mark, and undoing one, takes a reason")
	}
	latest, err := tx.visibleFile(r.ID, r.File.Name)
	if err != nil {
		return Response{}, err
	}
	if r.Op == OpFileUnsupersede {
		return s.undoMark(tx, a, r, why)
	}
	if err := tx.supersedes(r, latest); err != nil {
		return Response{}, err
	}
	m := Supersession{Name: r.File.Name, Version: r.Version, With: r.Supersede.With, WithVersion: r.Supersede.WithVersion,
		Why: why, By: a.Name, Item: sessionItem(tx, a), At: s.now()}
	m = tx.addMark(r.ID, m)
	tx.AppendUpdate(a, Request{ID: r.ID}, "superseded", fmt.Sprintf("supersession %d marked: %s", m.ID, why), s.now())
	m.State = MarkCurrent
	return Response{Supersessions: []Supersession{m}}, nil
}

// supersedes refuses r's mark of a file, now at latest, unless both files are
// visible and at the versions named, and the mark leads to a file that nothing
// supersedes.
func (t *Tx) supersedes(r Request, latest InitiativeFile) error {
	w := r.Supersede
	if w.Mark != 0 {
		return problem(400, "only undoing a mark takes its number")
	}
	if w.With == r.File.Name {
		return problem(400, "a file cannot supersede itself: save another version over it")
	}
	if err := atLatest(latest, r.Version); err != nil {
		return err
	}
	with, err := t.visibleFile(r.ID, w.With)
	if err != nil {
		return err
	}
	if err := atLatest(with, w.WithVersion); err != nil {
		return err
	}
	marks := t.marks(r.ID)
	if m, ok := marks[fileVersion{latest.Name, latest.Version}]; ok {
		return problem(409, "supersession %d marks %q version %d already: undo it first", m.ID, latest.Name, latest.Version)
	}
	if marks.leads(with.Name, with.Version, latest.Name) {
		return problem(409, "%q is superseded, directly or through others, by %q: the two would supersede each other", with.Name, latest.Name)
	}
	if next := marks.replacement(with.Name, with.Version); next != nil {
		return problem(409, "%q is superseded itself, by %q: name the file to read now", with.Name, next.Name)
	}
	return nil
}

// undoMark ends the mark r numbers, which the version of its file need not be
// the latest for.
func (s Service) undoMark(tx *Tx, a Actor, r Request, why string) (Response, error) {
	if r.Supersede.With != "" || r.Supersede.WithVersion != 0 || r.Version != 0 {
		return Response{}, problem(400, "undoing a mark takes only its number and a reason")
	}
	m, ok := tx.mark(r.ID, r.Supersede.Mark)
	switch {
	case !ok || m.Name != r.File.Name:
		return Response{}, problem(404, "%q has no supersession %d", r.File.Name, r.Supersede.Mark)
	case m.Undone != nil:
		return Response{}, problem(409, "supersession %d is undone already", m.ID)
	}
	m.Undone = &Undoing{Why: why, By: a.Name, Item: sessionItem(tx, a), At: s.now()}
	tx.undoMark(m)
	tx.AppendUpdate(a, Request{ID: r.ID}, "supersession-undone", fmt.Sprintf("supersession %d undone: %s", m.ID, why), s.now())
	m.State = MarkUndone
	if _, hidden := tx.initiativeFile(r.ID, m.With, 0); hidden {
		m.With, m.WithVersion = "", 0
	}
	return Response{Supersessions: []Supersession{m}}, nil
}

// visibleFile is the latest version of a file that is not hidden.
func (t *Tx) visibleFile(id, name string) (InitiativeFile, error) {
	f, hidden := t.initiativeFile(id, name, 0)
	if hidden || f.Version == 0 {
		return InitiativeFile{}, problem(404, "no such file %q", name)
	}
	return f, nil
}

// atLatest refuses a version of f that is not its latest: whoever named it has
// not read what the file says now.
func atLatest(f InitiativeFile, version int) error {
	if version == f.Version {
		return nil
	}
	return &Problem{Status: 409, Reason: ReasonFileVersion, Message: fmt.Sprintf(
		"%q is at version %d, not %d: read it, then name that version", f.Name, f.Version, version)}
}
