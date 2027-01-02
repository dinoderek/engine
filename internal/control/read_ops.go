package control

import (
	"slices"
	"sort"
)

// readOps change no record: each runs on a view, beside the others.
var readOps = []string{"unattended-show", "decisions", "conversion-preview", "get", "list", "plan-view", "updates", "inbox", "attempts", "merge-queue", "session-view", "host-status", "host-log", OpHostQuietShow, "balance-show", "recovery-status", "overview", "summary", "plan-detail", "reviews", "timeline", "timeline-floor", "review-metrics", "review-export", "timeline-export", "archive-list", "archive-get", "gate-runs", "gate-report", "gate-adoption", OpProgress, OpStatus, OpFleetQueue, OpReportSettings, OpChangePreview, OpDeleted, OpInitiative, OpInitiatives, OpBrief, OpLoad, OpOutcomes, OpPage, OpFileGet, OpFileList, OpFileSuperseded, OpMeasureList, OpSearch, OpFindingGet, OpInitiativeSettings, OpAssists, OpAssignmentGet, OpAssignmentShow, OpAssignmentList}

func (s Service) readItems(tx *Tx, a Actor, r Request) (Response, error) {
	reads := reachOf(tx, a)
	if r.ID != "" && !reads.item(tx.item(r.ID)) {
		return Response{}, problem(403, "item is outside this execution's read scope")
	}
	if r.Op == "get" {
		out, err := get(tx, r.ID)
		if err == nil {
			s.describeWait(tx, out.Item)
		}
		return out, err
	}
	if r.Op == "attempts" {
		return Response{Attempts: attemptsOf(tx, reads, r.ID)}, nil
	}
	out := Response{}
	if r.State == KindInitiative && r.ID != "" && tx.item(r.ID).Kind != "repo" {
		return Response{}, problem(404, "unknown repository %s", r.ID)
	}
	items := tx.ItemsByKindUnder(r.State, r.ID)
	if r.Waiting && r.ID == "" {
		items = append(items, tx.WaitingPlans()...)
	}
	if tx.item(r.ID).Kind != "plan" {
		items = withoutCards(items)
	}
	for _, item := range items {
		if reads.item(item) {
			item = withStatus(tx, item)
			s.describeWait(tx, &item)
			out.Items = append(out.Items, item)
		}
	}
	sort.Slice(out.Items, func(i, j int) bool { return Number(out.Items[i].ID) < Number(out.Items[j].ID) })
	out.Items = withDelivery(tx, out.Items)
	return out, nil
}

// attemptsOf are the attempts of id, or of every plan and task, that reads
// covers, oldest first.
func attemptsOf(tx *Tx, reads reach, id string) []Attempt {
	attempts := tx.AttemptsFor(id)
	var ids []string
	for _, at := range attempts {
		ids = append(ids, at.Item)
	}
	items := tx.ItemsByID(ids)
	attempts = slices.DeleteFunc(attempts, func(at Attempt) bool { return !reads.item(items[at.Item]) })
	oldestFirst(attempts)
	return attempts
}

// workerItem reports whether a may act for id: a session on its own item, a
// planner on its plan's tasks and an initiative's own on its plans and theirs.
// It grants no read (reach).
func workerItem(tx *Tx, a Actor, id string) bool {
	if a.Role == "operator" || a.Role == "coordinator" {
		return true
	}
	owner := executionOwner(tx, a)
	item := tx.item(id)
	return id == owner.ID || owner.Kind == "plan" && item.Plan == owner.ID || owner.Kind == KindInitiative && initiativeOf(tx, item) == owner.ID
}
