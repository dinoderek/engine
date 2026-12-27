package control

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// After a drop the coordinator closes the task's PR and removes its worktree
// from each host it ran on. What is done is recorded on the drop itself, so a
// reopen, which ends the drop, calls off the rest, and no pass repeats a step.

// The updates a drop's cleanup leaves on its task: its PR was closed, and all
// of it is done.
const (
	KindDropPRClosed = "drop-pr-closed"
	KindDropCleaned  = "drop-cleaned"
)

// DropCleanup is how far the cleanup after a task's drop is.
type DropCleanup struct {
	// Saved are the hosts whose session, ended by no stop or move, was closed
	// with its branch pushed; Removed those whose worktree is settled.
	Saved   []string `json:"saved,omitempty"`
	Removed []string `json:"removed,omitempty"`
	// PRSettled is set once the task's PR is closed, or left open for good.
	PRSettled bool `json:"pr_settled,omitempty"`
	// Left is what the cleanup leaves for the operator, a sentence or two each.
	Left []string `json:"left,omitempty"`
	// Failures counts the tries since the last step that worked, and Due is
	// when the next is made; Told is set once the operator heard of them.
	Failures int       `json:"failures,omitempty"`
	Due      time.Time `json:"due,omitzero"`
	Told     bool      `json:"told,omitempty"`
	Done     bool      `json:"done,omitempty"`
}

// CleanedUp is how far the cleanup after d is.
func (d *Drop) CleanedUp() DropCleanup {
	if d == nil || d.Cleanup == nil {
		return DropCleanup{}
	}
	return *d.Cleanup
}

// DropProgress is one step of a drop's cleanup: one of Saved and Removed, a
// host, PRSettled, Done or Failure, why the step must be tried again. ClosedPR
// is the PR a step closed, and Left what one leaves for the operator. Tell
// tells them of a failure at once.
type DropProgress struct {
	Saved, Removed  string
	PRSettled, Done bool
	ClosedPR        string
	Left, Failure   string
	Tell            bool
}

// uncleaned selects the dropped tasks whose cleanup is not done.
const uncleaned = "state='" + StateCancelled + "' AND kind='task' AND CASE WHEN json_valid(data) THEN" +
	" json_extract(data, '$.dropped.at') IS NOT NULL AND json_extract(data, '$.dropped.cleanup.done') IS NULL END"

// DropsToClean are the dropped tasks, deleted ones too, whose cleanup has a
// step due by now, the longest due first.
func (t *Tx) DropsToClean(now time.Time) []Item {
	items := slices.DeleteFunc(fetchAll[Item](t, "SELECT data FROM items INDEXED BY items_uncleaned WHERE "+uncleaned+byNumber),
		func(i Item) bool { return i.Dropped.CleanedUp().Due.After(now) })
	slices.SortStableFunc(items, func(x, y Item) int { return x.Dropped.CleanedUp().Due.Compare(y.Dropped.CleanedUp().Due) })
	return items
}

// RecordDropCleanup records step p of the cleanup after task's drop made at
// dropped. A drop that has ended since, as by a reopen, records nothing but a
// PR it closed, for the next session to be told of. A
// failure is due again after the run archive's waits, without end: the
// operator is told of it at once with p.Tell, else at the last of the
// archive's tries, and once in all. When all is done, they are told what is
// left.
func (s Service) RecordDropCleanup(task string, dropped time.Time, p DropProgress) error {
	return s.write(func(tx *Tx) error {
		item := tx.item(task)
		if p.ClosedPR != "" {
			tx.AppendUpdate(coordinatorActor, Request{ID: item.ID}, KindDropPRClosed, "closed "+p.ClosedPR+", as the task is dropped; its branch is kept on origin", s.now())
		}
		if item.State != StateCancelled || item.Dropped == nil || !item.Dropped.At.Equal(dropped) || item.Dropped.CleanedUp().Done {
			return nil
		}
		d := *item.Dropped
		c := d.CleanedUp()
		if p.Failure != "" {
			c.Due = s.now().Add(min(archiveRetry<<min(c.Failures, maxArchiveFailures), archiveRetryMax))
			c.Failures++
			if p.Tell || c.Failures >= maxArchiveFailures {
				s.tellUnfinished(tx, item, &c, p.Failure)
			}
		} else {
			c.Failures, c.Due = 0, time.Time{}
		}
		if p.Saved != "" {
			c.Saved = append(slices.Clone(c.Saved), p.Saved)
		}
		if p.Removed != "" {
			c.Removed = append(slices.Clone(c.Removed), p.Removed)
		}
		if p.Left != "" {
			c.Left = append(slices.Clone(c.Left), p.Left)
		}
		c.PRSettled, c.Done = c.PRSettled || p.PRSettled, p.Done
		d.Cleanup = &c
		item.Dropped = &d
		tx.PutItem(item)
		if p.Done {
			s.cleanedUp(tx, item, c)
		}
		return nil
	})
}

// cleanedUp says on item that the cleanup c after its drop is done, and tells
// the operator what is left, if anything.
func (s Service) cleanedUp(tx *Tx, item Item, c DropCleanup) {
	text := "cleaned up after the drop"
	if len(c.Removed) > 0 {
		text += ", on " + strings.Join(c.Removed, ", ")
	}
	if len(c.Left) > 0 {
		text += "; the operator was told what is left"
		s.tellDrop(tx, item, "was not all cleaned up", Paragraphs(c.Left...))
	}
	tx.AppendUpdate(coordinatorActor, Request{ID: item.ID}, KindDropCleaned, text, s.now())
}

// TellDropPush tells the operator, once in all of a drop's cleanup, that
// origin lacks work of dropped task: lacks says what, and where. The release
// that found it pushes again on each pass.
func (s Service) TellDropPush(task, lacks string) error {
	return s.write(func(tx *Tx) error {
		item := tx.item(task)
		if item.State != StateCancelled || item.Dropped == nil {
			return nil
		}
		d := *item.Dropped
		c := d.CleanedUp()
		if c.Told {
			return nil
		}
		s.tellUnfinished(tx, item, &c, lacks)
		d.Cleanup = &c
		item.Dropped = &d
		tx.PutItem(item)
		return nil
	})
}

// tellUnfinished tells the operator why the cleanup c after item's drop
// cannot go on, unless they heard already.
func (s Service) tellUnfinished(tx *Tx, item Item, c *DropCleanup, why string) {
	if c.Told {
		return
	}
	c.Told = true
	s.tellDrop(tx, item, "its cleanup is held up", Paragraphs(why, "Engine keeps trying, and keeps the worktree until it can go on."))
}

func (s Service) tellDrop(tx *Tx, item Item, how, detail string) {
	tx.AppendMessage(coordinatorActor, Request{ID: NoticeItem(tx, item), Recipient: "operator"}, "say",
		NoticeOf(NoticeCleanup, fmt.Sprintf("%s is dropped, but %s.", item.ID, how), detail, ""), s.now())
}
