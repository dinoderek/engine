package telegram

import (
	"context"
	"errors"
	"maps"
	"reflect"
	"slices"

	"github.com/dinoderek/engine/internal/control"
)

// followed is a plan Telegram follows, as one read found it: its record
// before this pass, and the record as this pass leaves it.
type followed struct {
	plan
	was, now control.PlanMessage
	// starts and ends are the tasks whose start and finish were not told.
	starts, ends []task
}

// planMessages follows each plan Telegram has seen running, as the setting
// plan_messages says: in one silent message edited on each change, with a
// silent message for each task's start and finish, or not at all until it
// completes, which rings in every mode. Its record is written before the first
// send, so a restart sends what is still owed. With routine messages off it
// sends nothing, and keeps the record so that none is owed later.
func (l *Loop) planMessages(ctx context.Context, s control.ReportSettings) error {
	plans, err := l.follow(ctx)
	if err != nil {
		return err
	}
	var failures []error
	for _, f := range plans {
		tell := l.tellPlan
		if !s.Routine() {
			tell = l.passPlan
		}
		if err := tell(ctx, f, s.PlanMessages); err != nil {
			failures = append(failures, err)
			var refused *apiError
			if !errors.As(err, &refused) || refused.Code != 400 {
				break // Telegram takes nothing now: the next pass tries again
			}
		}
	}
	return errors.Join(failures...)
}

// follow reads every plan now coordinated or already followed, by number,
// and records those seen for the first time. What such a plan had finished
// by then is told in its own message only.
func (l *Loop) follow(ctx context.Context) ([]followed, error) {
	var out []followed
	var fresh []control.PlanMessage
	err := l.Service.Store.Read(ctx, func(tx *control.Tx) error {
		records := map[string]control.PlanMessage{}
		for _, m := range tx.PlanMessages() {
			records[m.Plan] = m
		}
		plans := tx.ItemsByID(slices.Collect(maps.Keys(records)))
		for _, it := range tx.CoordinatedItems() {
			if _, ok := records[it.ID]; !ok && it.Kind == "plan" && !control.Closed(it.State) {
				plans[it.ID] = it
			}
		}
		for id, it := range plans {
			was, seen := records[id]
			f := followPlan(tx, it, was, !seen)
			if !seen {
				fresh = append(fresh, f.was)
			}
			out = append(out, f)
		}
		return nil
	})
	if err == nil && len(fresh) > 0 {
		err = l.Service.Store.Write(ctx, func(tx *control.Tx) error {
			for _, m := range fresh {
				tx.SavePlanMessage(m)
			}
			return nil
		})
	}
	slices.SortFunc(out, func(a, b followed) int { return control.Number(a.id) - control.Number(b.id) })
	return out, err
}

// followPlan is it with its tasks and what of them its record was does not
// say yet. A plan first seen now has its finishes recorded as told.
func followPlan(tx *control.Tx, it control.Item, was control.PlanMessage, first bool) followed {
	was.Plan = it.ID
	f := followed{plan: readPlan(tx, it), was: was, now: was}
	f.now.Started, f.now.Finished = slices.Clone(was.Started), slices.Clone(was.Finished)
	for _, t := range f.tasks {
		if t.started && !slices.Contains(was.Started, t.id) {
			f.starts, f.now.Started = append(f.starts, t), append(f.now.Started, t.id)
		}
		if t.state == "done" && !slices.Contains(was.Finished, t.id) {
			t.finished = tx.FinishedAt(t.id)
			f.ends = append(f.ends, t)
		}
	}
	slices.SortStableFunc(f.ends, func(a, b task) int { return a.finished.Compare(b.finished) })
	for _, t := range f.ends {
		f.now.Finished = append(f.now.Finished, t.id)
	}
	if first {
		f.starts = slices.DeleteFunc(f.starts, func(t task) bool { return t.state == "done" })
		f.ends = nil
		f.was.Finished = f.now.Finished
		for _, t := range f.tasks {
			if t.started && t.state == "done" {
				f.was.Started = append(f.was.Started, t.id)
			}
		}
	}
	f.order(f.now.Finished)
	return f
}

// tellPlan sends what mode owes on f, and forgets f once its end is told.
func (l *Loop) tellPlan(ctx context.Context, f followed, mode string) error {
	m := f.now
	if mode == control.PlanMessagesTask {
		var err error
		if m, err = l.tellTasks(ctx, f); err != nil {
			return err
		}
	}
	text := f.text(l.Dashboard)
	if f.state == "done" && !m.Told {
		if _, err := l.send(ctx, text, noKeys, false); err != nil {
			return err
		}
		m.Told = true
		if err := l.savePlan(ctx, m); err != nil {
			return err
		}
	}
	closed := control.Closed(f.state)
	if mode == control.PlanMessagesPlan && (m.Message != 0 || !closed) {
		var err error
		if m, err = l.showPlan(ctx, m, text, closed); err != nil {
			return err
		}
	}
	return l.keepPlan(ctx, f, m)
}

// passPlan is tellPlan sending nothing: what f owes counts as told. A message
// sent before is still edited, so it does not go on saying what is over.
func (l *Loop) passPlan(ctx context.Context, f followed, mode string) error {
	m := f.now
	if text := f.text(l.Dashboard); mode == control.PlanMessagesPlan && m.Message != 0 && m.Text != text {
		if err := l.editOrLose(ctx, m.Message, text, noKeys); err != nil {
			return err
		}
		m.Text = text
	}
	return l.keepPlan(ctx, f, m)
}

// keepPlan stores m as f's record, or forgets f once it is over.
func (l *Loop) keepPlan(ctx context.Context, f followed, m control.PlanMessage) error {
	switch {
	case control.Closed(f.state):
		return l.Service.Store.Write(ctx, func(tx *control.Tx) error {
			tx.DropPlanMessage(m.Plan)
			return nil
		})
	case reflect.DeepEqual(m, f.was):
		return nil
	}
	return l.savePlan(ctx, m)
}

// tellTasks sends one silent message for each task's start and finish not
// told yet, recording each, and returns the record as they leave it.
func (l *Loop) tellTasks(ctx context.Context, f followed) (control.PlanMessage, error) {
	m := f.was
	tell := func(text string, told *[]string, id string) error {
		if _, err := l.send(ctx, text, noKeys, true); err != nil {
			return err
		}
		*told = append(slices.Clone(*told), id)
		return l.savePlan(ctx, m)
	}
	for _, t := range f.starts {
		if err := tell(t.startText(l.Dashboard), &m.Started, t.id); err != nil {
			return m, err
		}
	}
	for _, t := range f.ends {
		if err := tell(t.finishText(l.Dashboard), &m.Finished, t.id); err != nil {
			return m, err
		}
	}
	return m, nil
}

// showPlan makes m's message show text: it sends the message, silently, or
// edits it when text changed. One the operator deleted is sent again, once,
// unless its plan is closed.
func (l *Loop) showPlan(ctx context.Context, m control.PlanMessage, text string, closed bool) (control.PlanMessage, error) {
	if m.Message != 0 {
		if m.Text == text {
			return m, nil
		}
		err := l.edit(ctx, m.Message, text)
		var refused *apiError
		switch {
		case errors.As(err, &refused) && refused.Gone && !m.Resent && !closed:
			m.Message, m.Resent = 0, true
			if err := l.savePlan(ctx, m); err != nil {
				return m, err
			}
		case err != nil && (refused == nil || refused.Code != 400):
			return m, err
		default:
			l.log(err)
			m.Text = text
			return m, nil
		}
	}
	message, err := l.send(ctx, text, noKeys, true)
	if err != nil {
		return m, err
	}
	m.Message, m.Text = message, text
	return m, l.savePlan(ctx, m)
}

func (l *Loop) savePlan(ctx context.Context, m control.PlanMessage) error {
	return l.Service.Store.Write(ctx, func(tx *control.Tx) error {
		tx.SavePlanMessage(m)
		return nil
	})
}
