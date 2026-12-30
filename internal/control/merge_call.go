package control

import (
	"cmp"
	"slices"
	"time"
)

// mergeCall is a host call of the merge queue that is out now: the entry it
// was made for, and where and since when. It is kept in process only, as a
// restarted server gets no reply, and outlives its entry's withdrawal.
type mergeCall struct {
	entry QueueEntry
	host  string
	at    time.Time
	// readback is whether it asks what became of an earlier call.
	readback bool
}

// BeginMerge checks the queue entry under the writer lock, then pins the
// task to its plan until the coordinator has recorded the host's answer.
// Withdrawal can remove the queue entry meanwhile. Only a live call needs
// the extra pin, since no reply can reach a restarted coordinator.
func (s Service) BeginMerge(entry QueueEntry, readback bool) (release func(), err error) {
	err = s.write(func(tx *Tx) error {
		current, ok := tx.QueueEntry(entry.Task)
		item := tx.item(entry.Task)
		if !ok || current != entry || item.PlanMove != nil {
			return nil
		}
		call := mergeCall{entry: entry, host: tx.attempt(item.Attempt).Host, at: s.now(), readback: readback}
		if _, busy := s.Store.mergeCalls.LoadOrStore(entry.Task, call); !busy {
			release = func() { s.Store.mergeCalls.Delete(entry.Task) }
		}
		return nil
	})
	if err != nil && release != nil {
		release()
		release = nil
	}
	return release, err
}

func (s Service) merging(task string) bool {
	_, ok := s.Store.mergeCalls.Load(task)
	return ok
}

// callsOut are the merge queue's host calls out now, oldest first.
func (s Service) callsOut() []mergeCall {
	var out []mergeCall
	s.Store.mergeCalls.Range(func(_, v any) bool {
		out = append(out, v.(mergeCall))
		return true
	})
	slices.SortFunc(out, func(a, b mergeCall) int {
		return cmp.Or(a.at.Compare(b.at), a.entry.Request-b.entry.Request)
	})
	return out
}

// Use the queue and outstanding calls independently of the current graph.
// An edit may have removed the terminal task while its merge is running.
func (s Service) mergingFinal(tx *Tx, plan Item, tasks []Item) string {
	for _, task := range tasks {
		if s.merging(task.ID) {
			return task.ID
		}
	}
	for _, e := range tx.QueueOf(plan.Repo) {
		if e.Phase == QueueCheck && tx.item(e.Task).Plan == plan.ID {
			return e.Task
		}
	}
	return ""
}
