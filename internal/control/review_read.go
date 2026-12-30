package control

import (
	"database/sql"
	"slices"
	"time"
)

// exportPage is about the most bytes of records one export page holds,
// within a response's limit (maxBody), unless Service.exportPage sets
// another. A page holds at least one task.
const exportPage = 1 << 20

// ExportPage is one page of an export: the selected tasks' rounds or
// timeline events, task by task. Next, when set, is the last task the page
// holds: the next page's request asks for the tasks after it.
type ExportPage struct {
	Reviews []ReviewRound   `json:"reviews,omitempty"`
	Events  []TimelineEvent `json:"events,omitempty"`
	Next    string          `json:"next,omitempty"`
}

// filterField refuses a filter on any operation but the metrics read and
// the exports.
func filterField(r Request) error {
	if r.Filter != nil && !slices.Contains([]string{"review-metrics", "review-export", "timeline-export"}, r.Op) {
		return problem(400, "only review-metrics, review-export and timeline-export take a filter")
	}
	return nil
}

// ReviewedTaskIDs are the tasks with a review round or a delivery audit,
// by number.
func (t *Tx) ReviewedTaskIDs() []string {
	var out []string
	t.rows(func(rows *sql.Rows) error {
		var id string
		err := rows.Scan(&id)
		out = append(out, id)
		return err
	}, "SELECT task FROM (SELECT task FROM reviews UNION SELECT task FROM review_audits) WHERE "+live("task")+byNumberOf("task"))
	return out
}

// taskReviews are the review records of each task that has any, after the
// one numbered after, that a may read and f's repo, plan and task select:
// in task order, and as candidates for f.Selected.
func taskReviews(tx *Tx, a Actor, f ReviewFilter, after int) []Item {
	ids := tx.ReviewedTaskIDs()
	if f.Task != "" {
		ids = slices.DeleteFunc(ids, func(id string) bool { return id != f.Task })
	}
	ids = slices.DeleteFunc(ids, func(id string) bool { return Number(id) <= after })
	items, reads := tx.ItemsByID(ids), reachOf(tx, a)
	var out []Item
	for _, id := range ids {
		it, ok := items[id]
		if ok && (f.Repo == "" || it.Repo == f.Repo) && (f.Plan == "" || it.Plan == f.Plan) && reads.item(it) {
			out = append(out, it)
		}
	}
	return out
}

// reviewsOfTask are task's review records, as the metrics read them.
func reviewsOfTask(tx *Tx, task Item) TaskReviews {
	t := TaskReviews{Task: task.ID, Repo: task.Repo, Plan: task.Plan,
		Rounds: assembleReviews(tx.ReviewsOf(task.ID), tx.FindingsOf(task.ID)), Audits: tx.ReviewAuditsOf(task.ID)}
	for q := range tx.QuestionsAbout(task.ID) {
		if q.Class == "review" {
			t.Escalations = append(t.Escalations, q.At)
		}
	}
	return t
}

// reviewMetrics is the review-metrics read: the metrics of the tasks the
// request's filter selects among those its actor may read.
func reviewMetrics(tx *Tx, a Actor, r Request) (Response, error) {
	f := filterOf(r)
	var tasks []TaskReviews
	for _, it := range taskReviews(tx, a, f, 0) {
		tasks = append(tasks, reviewsOfTask(tx, it))
	}
	m := ComputeReviewMetrics(tasks, f)
	return Response{Metrics: &m}, nil
}

// exportRecords is a review-export or timeline-export read: a page of the
// selected tasks' rounds or timeline events, from the task after the one
// numbered r.After.
func (s Service) exportRecords(tx *Tx, a Actor, r Request) (Response, error) {
	f := filterOf(r)
	page, size := ExportPage{}, 0
	limit := s.exportPage
	if limit == 0 {
		limit = exportPage
	}
	for _, it := range taskReviews(tx, a, f, r.After) {
		t, ok := f.Selected(reviewsOfTask(tx, it))
		if !ok {
			continue
		}
		var add ExportPage
		if r.Op == "review-export" {
			add.Reviews = t.Rounds
		} else {
			tl := timelineOf(tx, it, s.now())
			scopeTimeline(tx, a, tl.Events)
			add.Events = tl.Events
		}
		n := len(Encode(add))
		if size > 0 && size+n > limit {
			return Response{Export: &page}, nil
		}
		page.Reviews = append(page.Reviews, add.Reviews...)
		page.Events = append(page.Events, add.Events...)
		page.Next, size = it.ID, size+n
	}
	page.Next = ""
	return Response{Export: &page}, nil
}

// filterOf is the request's filter, its times in UTC; none selects all.
func filterOf(r Request) ReviewFilter {
	if r.Filter == nil {
		return ReviewFilter{}
	}
	f := *r.Filter
	f.Since, f.Until = utc(f.Since), utc(f.Until)
	return f
}

func utc(t time.Time) time.Time {
	if t.IsZero() {
		return t
	}
	return t.UTC()
}
