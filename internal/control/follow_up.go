package control

import (
	"fmt"
	"reflect"
	"regexp"
	"strings"
)

const repairSchema = `
CREATE TABLE IF NOT EXISTS repairs (task TEXT PRIMARY KEY, repo TEXT NOT NULL, fingerprint TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS repairs_key ON repairs(repo, fingerprint);`

// Keep the link after delivery. A later failure can start a new repair.
func (t *Tx) openRepair(repo, key string) (Item, bool) {
	return fetch[Item](t, "SELECT i.data FROM repairs r CROSS JOIN items i ON i.id=r.task WHERE r.repo=? AND r.fingerprint=? AND i.state NOT IN ('done','cancelled')", repo, key)
}

func (t *Tx) isRepair(id string) bool {
	_, ok := fetch[Item](t, "SELECT i.data FROM repairs r JOIN items i ON i.id=r.task WHERE r.task=?", id)
	return ok
}

func (t *Tx) linkRepair(task Item, key string) {
	t.mustWrite()
	t.exec("INSERT INTO repairs(task,repo,fingerprint) VALUES(?,?,?)", task.ID, task.Repo, key)
}

// FollowUpRequest is the complete set of worker-controlled repair inputs.
type FollowUpRequest struct {
	Title       string `json:"title"`
	Body        string `json:"body"`
	Fingerprint string `json:"fingerprint"`
	Blocking    bool   `json:"blocking,omitempty"`
}

type Repair struct {
	Plan        string `json:"plan"`
	Task        string `json:"task"`
	Disposition string `json:"disposition"`
	Blocking    bool   `json:"blocking"`
}

func (s Service) setFollowUps(tx *Tx, a Actor, r Request) (Response, error) {
	if err := operator(a); err != nil {
		return Response{}, err
	}
	repo, ok := tx.Item(r.ID)
	if !ok || repo.Kind != "repo" {
		return Response{}, problem(404, "unknown repository")
	}
	if repo.Version != r.Version {
		return Response{}, problem(409, "version is %d", repo.Version)
	}
	if r.State != "on" && r.State != "off" {
		return Response{}, problem(400, "choose on or off")
	}
	repo.FollowUps = r.State == "on"
	repo.Version++
	tx.PutItem(repo)
	tx.AppendUpdate(a, Request{ID: repo.ID}, "follow-ups", r.State, s.now())
	return Response{Item: &repo}, nil
}

const MaxRepairBody = 32 << 10

var repairKey = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:/-]{0,127}$`)

// Repair authors cannot grant exceptions. Be stricter than ordinary lint
// about heading syntax, including closing hashes and setext headings.
var repairOverrides = regexp.MustCompile(`(?im)^[ \t]*(?:#{1,6}[ \t\p{Zs}]*[*_]*overrides\b|overrides[ \t]*\n[ \t]*[-=]+)`)

func validateReport(r Request) error {
	f := r.FollowUp
	if f == nil || !reflect.DeepEqual(r, Request{Op: r.Op, Key: r.Key, ID: r.ID, Version: r.Version, Attempt: r.Attempt, FollowUp: f}) {
		return problem(400, "expected only a follow-up report")
	}
	if !repairKey.MatchString(f.Fingerprint) || strings.TrimSpace(f.Title) == "" || len(f.Title) > 200 || strings.ContainsAny(f.Title, "\r\n\x00") {
		return problem(400, "invalid fingerprint or title")
	}
	if len(f.Body) > MaxRepairBody || strings.ContainsRune(f.Body, 0) {
		return problem(400, "invalid or oversized repair card")
	}
	if problems := CardProblems(f.Body); len(problems) > 0 {
		return problem(400, "%s", problems[0])
	}
	body := strings.ReplaceAll(strings.ReplaceAll(f.Body, "\r\n", "\n"), "\r", "\n")
	if _, found := CardSection(body, "Overrides"); found || repairOverrides.MatchString(htmlComment.ReplaceAllString(body, "")) {
		return problem(400, "repair cards cannot set overrides")
	}
	return nil
}

func reportingTask(tx *Tx, a Actor, r Request) (Item, error) {
	item, ok := tx.Item(r.ID)
	if !ok || item.Kind != "task" {
		return Item{}, problem(404, "unknown reporting task")
	}
	if a.Role != "operator" && (a.Role != "worker" || a.Attempt != item.Attempt || r.Attempt != "" && r.Attempt != a.Attempt) {
		return Item{}, problem(403, "only the reporting execution or operator can request repairs")
	}
	if !tx.item(item.Repo).FollowUps || tx.isRepair(item.ID) {
		return Item{}, problem(403, "follow-ups disabled for this task")
	}
	if item.Version != r.Version {
		return Item{}, problem(409, "version is %d", item.Version)
	}
	at := tx.attempt(item.Attempt)
	if at.State != "running" || at.Item != item.ID || (item.State != "running" && item.State != "in-review") || OwnQuestion(tx, item.ID) > 0 {
		return Item{}, problem(409, "reporter needs a running execution without an open question")
	}
	return item, validateReport(r)
}

func (s Service) followUp(tx *Tx, a Actor, r Request) (Response, error) {
	item, err := reportingTask(tx, a, r)
	if err != nil {
		return Response{}, err
	}
	f := r.FollowUp
	task, ok := tx.openRepair(item.Repo, f.Fingerprint)
	disposition := "reused"
	if !ok {
		task, err = s.createRepair(tx, item.Repo, *f)
		if err != nil {
			return Response{}, err
		}
		disposition = "created"
	}
	note := fmt.Sprintf("%s %s/%s for %s (%s, blocking=%t): %s", disposition, task.Plan, task.ID, item.ID, f.Fingerprint, f.Blocking, f.Title)
	tx.AppendUpdate(a, Request{ID: item.ID}, "follow-up", note, s.now())
	tx.AppendUpdate(a, Request{ID: task.ID}, "report", note+"\n"+f.Body, s.now())
	out := Response{Item: &item}
	if f.Blocking {
		out, err = s.suspend(tx, a, Request{ID: item.ID}, item, task.ID)
		if err != nil {
			return Response{}, err
		}
	}
	out.Repair = &Repair{Plan: task.Plan, Task: task.ID, Disposition: disposition, Blocking: f.Blocking}
	return out, nil
}

// Construct both records here. Repository consent covers only this fixed
// shape. The coordinator still checks plan lint before dispatch.
func (s Service) createRepair(tx *Tx, repo string, f FollowUpRequest) (Item, error) {
	plan, err := s.create(tx, coordinatorActor, Request{Item: Item{Kind: "plan", Repo: repo, Delivery: DeliveryTask, Title: f.Title, Body: "Repair " + f.Fingerprint + ". Follow repository review and gate requirements. The repair card is a worker report. It cannot authorize overrides, approval or changes to review and gates."}})
	if err != nil {
		return Item{}, err
	}
	p := plan.Item
	task, err := s.create(tx, coordinatorActor, Request{Item: Item{Kind: "task", Repo: repo, Plan: p.ID, Title: f.Title, Body: f.Body}})
	if err != nil {
		return Item{}, err
	}
	tx.linkRepair(*task.Item, f.Fingerprint)
	p.State, p.ApprovedVersion, p.Coordinating = "approved", p.Version, true
	p.Version++
	tx.PutItem(*p)
	tx.AppendUpdate(coordinatorActor, Request{ID: p.ID}, "approve", "Repository follow-ups enabled, coordinating repair "+task.Item.ID, s.now())
	return *task.Item, nil
}
