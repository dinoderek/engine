package control

// BeginMerge checks the queue entry under the writer lock, then pins the
// task to its plan until the coordinator has recorded the host's answer.
// Withdrawal can remove the queue entry meanwhile. Only a live call needs
// the extra pin, since no reply can reach a restarted coordinator.
func (s Service) BeginMerge(entry QueueEntry) (release func(), err error) {
	err = s.write(func(tx *Tx) error {
		current, ok := tx.QueueEntry(entry.Task)
		if !ok || current != entry || tx.item(entry.Task).PlanMove != nil {
			return nil
		}
		if _, busy := s.Store.mergeCalls.LoadOrStore(entry.Task, entry.Request); !busy {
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
