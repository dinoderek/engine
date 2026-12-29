package controlrun

import (
	"cmp"
	"errors"

	"github.com/dinoderek/engine/internal/control"
)

// raise tells the operator p, a NoticeStuck of plan or its task cause.Item,
// once per cause key, and keeps the cause for the plan's own pass to record:
// it stands for as long as each pass raises it again.
func (c *Coordinator) raise(plan string, cause control.Cause, p control.Parts) error {
	c.keepCause(plan, cause, p)
	return c.notice(cause.Item, cause.Key, p)
}

// keepCause is raise without the notice. What p leads with is the cause's
// text, unless it has its own.
func (c *Coordinator) keepCause(plan string, cause control.Cause, p control.Parts) {
	cause.Text = cmp.Or(cause.Text, p.Lead)
	cause.Next = cmp.Or(cause.Next, p.Next, "engine updates "+cause.Item)
	c.raiseAll(plan, cause)
}

func (c *Coordinator) raiseAll(plan string, causes ...control.Cause) {
	if c.raised == nil {
		c.raised = map[string][]control.Cause{}
	}
	c.raised[plan] = append(c.raised[plan], causes...)
}

// keepFound raises again plan's causes that match, as its last pass recorded
// them: a host that gave no answer neither ends what it said before nor
// starts its time again.
func (c *Coordinator) keepFound(plan string, match func(control.Cause) bool) error {
	return read(c.Service.Store, func(tx *control.Tx) error {
		for _, cause := range tx.Causes(plan) {
			if match(cause) {
				c.raiseAll(plan, cause)
			}
		}
		return nil
	})
}

// unconfigured tells each plan of turns that the host configuration could
// not be read, for why: nothing is coordinated until it is. The causes its
// last whole pass found still stand beside it.
func (c *Coordinator) unconfigured(turns []turn, why error) error {
	p := control.NoticeOf(control.NoticeStuck, "The host configuration could not be read, so nothing is coordinated.", why.Error(), "engine setup")
	seen := map[string]bool{}
	var errs []error
	for _, t := range turns {
		if seen[t.plan] {
			continue
		}
		seen[t.plan] = true
		cause := control.Cause{Item: t.plan, Reason: control.StuckBlocked, Key: "configuration", Shared: "configuration",
			Text: p.Lead + " " + control.Summary(p.Detail), Next: p.Next}
		if err := c.notice(t.plan, "configuration/"+digest(p.Detail), p); err != nil && !keyUsed(err) {
			errs = append(errs, err)
		}
		errs = append(errs, c.Service.AddCause(t.plan, cause))
	}
	return errors.Join(errs...)
}
