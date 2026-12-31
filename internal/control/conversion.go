package control

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// Conversion is a read-only projection of switching modes.
type Conversion struct {
	Versions         map[string]int          `json:"versions"`
	Version          int                     `json:"version"`
	Snapshot         string                  `json:"snapshot"`
	Delivery         string                  `json:"delivery"`
	Delivered        []string                `json:"delivered"`
	Remaining        []string                `json:"remaining"`
	Stale            []string                `json:"stale,omitempty"`
	ApprovalRequired bool                    `json:"approval_required"`
	Acceptance       string                  `json:"acceptance,omitempty"`
	Gates            *GateContract           `json:"gates,omitempty"`
	Branch           string                  `json:"branch,omitempty"`
	Blockers         []string                `json:"blockers"`
	Queue            []QueueEntry            `json:"queue,omitempty"`
	Work             map[string]BranchStatus `json:"work,omitempty"`
}

// BranchStatus comes from the host of a retained task branch.
type BranchStatus struct {
	Head    string `json:"head,omitempty"`
	Problem string `json:"problem,omitempty"`
}

// probes is what of a plan the hosts and origin are asked before a conversion:
// its unfinished tasks' attempts, and its integration branch, if it has one that
// nothing landed on.
type probes struct {
	attempts []Attempt
	repo     Item
	branch   string
}

// converts is what to probe for r, or why r is refused before any host is asked:
// the write transaction decides again, on what stands then.
func converts(tx *Tx, a Actor, r Request) (probes, error) {
	if err := cmp.Or(authorizeExecution(tx, a), manages(a), resolveNames(tx, a, &r)); err != nil {
		return probes{}, err
	}
	if err := cmp.Or(initiativeField(tx, a, r), messageFields(a, r), deliveryFields(a, r)); err != nil {
		return probes{}, err
	}
	if r.Op == "delivery" {
		if _, err := takesDelivery(tx, r); err != nil {
			return probes{}, err
		}
		if _, replayed := tx.Receipt(receiptID(a, r)); replayed || r.Key == "" || len(r.Key) > 200 {
			return probes{}, problem(409, "a replay, or a request without a usable key, asks no host")
		}
	}
	plan := tx.item(r.ID)
	if plan.Kind != "plan" {
		return probes{}, problem(404, "unknown plan %s", r.ID)
	}
	out := probes{attempts: remainingAttempts(tx, plan.ID)}
	if in := plan.Integration; in != nil && in.Base != "" && !in.Integrated() {
		out.repo, out.branch = tx.item(plan.Repo), in.Branch
	}
	return out, nil
}

// checkConversion runs host reads outside the writer, once a may have them made
// (converts). Only an identical attempt can reuse its result inside the
// transaction. Missing results fail closed.
func (s *Service) checkConversion(a Actor, request Request) {
	var ask probes
	err := s.Store.Read(context.Background(), func(tx *Tx) (err error) {
		ask, err = converts(tx, a, request)
		return err
	})
	if err != nil {
		ask = probes{}
	}
	var tip string
	results := map[Attempt]BranchStatus{}
	repo, branch := ask.repo, ask.branch
	if s.CheckWork != nil {
		for _, at := range ask.attempts {
			if at.Reason != EndRefused {
				results[at] = s.CheckWork(at)
			}
		}
	}
	s.CheckWork = func(at Attempt) BranchStatus { return results[at] }
	if branch != "" && s.BranchTip != nil {
		tip = s.BranchTip(repo, branch)
	}
	s.BranchTip = func(r Item, b string) string {
		if r.ID == repo.ID && r.Version == repo.Version && branch == b {
			return tip
		}
		return ""
	}
}

func (s Service) preview(tx *Tx, a Actor, id string) (Response, error) {
	if err := manages(a); err != nil {
		return Response{}, err
	}
	plan, ok := tx.Item(id)
	if !ok || plan.Kind != "plan" {
		return Response{}, problem(404, "unknown plan %s", id)
	}
	c := s.conversion(tx, plan)
	// The snapshot covers a wait through another repository's work, whose
	// version is not shown to a session.
	reads := reachOf(tx, a)
	maps.DeleteFunc(c.Versions, func(id string, _ int) bool { return !reads.item(tx.item(id)) })
	return Response{Conversion: &c}, nil
}

func (s Service) conversion(tx *Tx, p Item) Conversion {
	tasks := tx.ItemsOfPlan(p.ID)
	repo := tx.item(p.Repo)
	c := Conversion{Versions: map[string]int{repo.ID: repo.Version}, Version: p.Version, Delivery: DeliveryPlan, ApprovalRequired: !approved(tx, p), Blockers: []string{}, Work: map[string]BranchStatus{}}
	if EffectiveDelivery(p) == DeliveryPlan {
		c.Delivery = DeliveryTask
	}
	if p.Coordinating {
		c.block("stop dispatch with engine plan stop " + p.ID)
	}
	if Closed(p.State) || p.Integration.Integrated() {
		c.block("delivery is fixed after integration or completion")
	}
	if in := p.Integration; in != nil && in.Base != "" && !in.Integrated() {
		if !in.Usable() || in.Tip != in.Base || s.BranchTip == nil || s.BranchTip(repo, in.Branch) != in.Base {
			c.block("integration branch unread or no longer at its base")
		}
	}
	if p.Integration != nil && p.Integration.Call != nil {
		c.block("unrecorded branch call outcome")
	}
	for _, it := range append(slices.Clone(tasks), p) {
		c.Versions[it.ID] = it.Version
		c.inspect(tx, it, s.CheckWork)
	}
	if c.Delivery == DeliveryPlan {
		c.target(tx, p, tasks)
	}
	c.Snapshot = fingerprint([]any{p, repo.Version, tasks, c})
	return c
}

func (c *Conversion) block(reason string) { c.Blockers = append(c.Blockers, reason) }

func (c *Conversion) target(tx *Tx, p Item, tasks []Item) {
	if p.Integration == nil {
		p.Integration = &Integration{Branch: integrationPrefix + p.ID + "-" + fingerprint(p)[:8]}
	}
	p.Delivery = DeliveryPlan
	if err := selectPlanDelivery(tx, &p); err != nil {
		c.block(err.Error())
	} else {
		c.Gates, c.Branch = p.Gates, p.Integration.Branch
	}
	if len(tasks) > 0 || p.State == "planned" {
		id, err := AcceptanceTask(DeliveryTasks(p, tasks))
		if err != nil {
			c.block("plan delivery needs one acceptance task: " + err.Error())
		}
		c.Acceptance = id
	}
	if err := deliveryCycle(tx, p, c.Versions); err != nil {
		c.block(err.Error())
	}
}

var taskInstructions = regexp.MustCompile(`(?i)\b(merge-ready|gh\s+pr\s+(create|merge)|(?:open|create|raise|submit|publish|merge)\s+(?:(?:a|an|the|your|one|its|draft|new)\s+)*(?:pr|pull request)|request\s+(?:(?:a|the)\s+)?merge)\b`)

func (c *Conversion) inspect(tx *Tx, it Item, check func(Attempt) BranchStatus) {
	if it.State == StateCancelled {
		return // nothing of it is left to convert
	}
	for _, q := range tx.QuestionStatuses(it.ID) {
		if q.State == "open" {
			c.block(fmt.Sprintf("%s open question %d", it.ID, q.ID))
		}
	}
	if entry, ok := tx.QueueEntry(it.ID); ok {
		c.Queue = append(c.Queue, entry)
		c.block(it.ID + " queued")
	}
	for _, at := range tx.AttemptsFor(it.ID) {
		if at.Reason == EndRefused && at.Unresolved {
			c.block(it.ID + " unresolved launch " + at.ID)
		}
		if at.State != "ended" {
			c.block(it.ID + " active attempt " + at.ID)
		}
		if it.Kind == "task" && it.State != "done" && at.Reason != EndRefused {
			c.inspectWork(at, check)
		}
	}
	if it.Attempt != "" {
		if _, ok := tx.Attempt(it.Attempt); !ok {
			c.block(it.ID + " missing attempt " + it.Attempt)
		}
	}
	if it.Kind != "task" {
		return
	}
	if it.Integrated != nil {
		c.block(it.ID + " already integrated")
	}
	if it.State == "done" && it.Integrated == nil {
		c.Delivered = append(c.Delivered, it.ID)
		return
	}
	c.Remaining = append(c.Remaining, it.ID)
	if it.PR != "" {
		c.block(it.ID + " unverified PR " + it.PR)
	}
	if slices.Contains([]string{"running", "in-review", "needs-human"}, it.State) {
		c.block(it.ID + " " + it.State)
	}
	if c.Delivery == DeliveryPlan && taskInstructions.MatchString(it.Title+"\n"+it.Body) {
		c.Stale = append(c.Stale, it.ID+" task PR or merge instructions")
		c.block(it.ID + " review task delivery instructions")
	}
}

func (c *Conversion) inspectWork(at Attempt, check func(Attempt) BranchStatus) {
	var status BranchStatus
	if check != nil {
		status = check(at)
	}
	if status.Head == "" && status.Problem == "" {
		status.Problem = "branch or worktree unread"
	}
	c.Work[at.ID] = status
	if status.Problem != "" {
		c.block(at.Item + " " + at.Host + " " + at.ID + " " + status.Problem)
	}
}

func (s Service) changePlanMode(tx *Tx, p *Item, r Request) error {
	c := s.conversion(tx, *p)
	if len(c.Blockers) > 0 {
		return problem(409, "%s", strings.Join(c.Blockers, "; "))
	}
	if (r.Snapshot != "" || c.Delivery == DeliveryPlan && len(c.Remaining) > 0) && r.Snapshot != c.Snapshot {
		return problem(409, "missing or stale snapshot: run engine plan preview %s", p.ID)
	}
	if c.Delivery == DeliveryPlan {
		p.Gates = c.Gates
		if p.Integration == nil {
			p.Integration = &Integration{Branch: c.Branch}
		}
	}
	return nil
}

// Track even external records that participate in the cycle check.
type conversionGraph struct {
	overlay
	versions map[string]int
}

func (g conversionGraph) item(id string) Item {
	it := g.overlay.item(id)
	g.versions[id] = it.Version
	return it
}

func remainingAttempts(tx *Tx, id string) []Attempt {
	var attempts []Attempt
	for _, t := range tx.ItemsOfPlan(id) {
		if !Closed(t.State) {
			attempts = append(attempts, tx.AttemptsFor(t.ID)...)
		}
	}
	return attempts
}
