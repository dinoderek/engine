package control

const moving = "CASE WHEN json_valid(data) THEN json_extract(data, '$.plan_move') END IS NOT NULL"
const moveSchema = "CREATE INDEX IF NOT EXISTS items_moving ON items(kind,id) WHERE " + moving + ";\n"

func (t *Tx) pendingChanges() []Item {
	return append(t.droppingItems(), t.movingTasks()...)
}

// Only the source plan can settle a branch call, even if it is stopped
// or its branch is held. Never transfer its unresolved request.
func (c *changing) moveWait(task Item) string {
	if c.s.merging(task.ID) {
		return "its merge"
	}
	if in := Root(c.tx, task).Integration; in != nil && in.Call != nil && in.Call.Task == task.ID {
		return "its integration"
	}
	return c.inFlight(task)
}

// Recheck the complete edit after the call. A late refusal must leave no
// partial edit and must not roll back unrelated changes in this pass.
// The one who asked for it, a session too, is checked as they were then. It
// returns what logs a session's move, once this is committed.
func (c *changing) applyMove(task Item) (log func()) {
	tx := c.tx
	if c.moveWait(task) != "" {
		return func() {}
	}
	m := task.PlanMove
	task.PlanMove = nil
	tx.PutItem(task)
	tx.exec("SAVEPOINT apply_move")
	actor := Actor{Name: m.By, Role: "operator"}
	if tx.attempt(m.By).ID != "" {
		actor.Role, actor.Attempt = "worker", m.By
	}
	r := Request{Op: "edit", ID: task.ID, Version: task.Version, Item: m.Card, Set: m.Set, PinReason: m.PinReason}
	trail := c.s.trailOf(actor, r)
	trail.names(tx, r)
	entry, _ := tx.QueueEntry(task.ID)
	check := c.unknownOutcome(task, entry)
	var out Response
	err := stillTransferable(tx, actor, r, task)
	if err == nil {
		out, err = c.s.changing(tx, actor).transfer(task, r)
	}
	if err != nil {
		tx.exec("ROLLBACK TO apply_move")
		out.Next = "Could not move " + task.ID + ": " + err.Error()
	}
	tx.exec("RELEASE apply_move")
	tx.AppendMessage(c.a, Request{ID: task.ID, Recipient: "operator"}, "say", NoticeOf(NoticeGeneric, out.Next, check, ""), c.now)
	trail.did(tx, r, out)
	return func() { trail.log(err) }
}

// stillTransferable checks a session's move again, now that it applies: its
// scope, what it edits and both plans.
func stillTransferable(tx *Tx, a Actor, r Request, task Item) error {
	if a.Role != "worker" {
		return nil
	}
	if err := sharedScope(tx, a, r); err != nil {
		return err
	}
	if err := sessionEdits(tx, a, r, task); err != nil {
		return err
	}
	return transferable(tx, a, r, task)
}

func (t *Tx) movingTasks() []Item {
	return fetchAll[Item](t, "SELECT data FROM items INDEXED BY items_moving WHERE kind='task' AND "+moving+byNumber)
}
