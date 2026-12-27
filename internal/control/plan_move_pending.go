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
func (c *changing) applyMove(task Item) {
	tx := c.tx
	if c.moveWait(task) != "" {
		return
	}
	m := task.PlanMove
	task.PlanMove = nil
	tx.PutItem(task)
	tx.exec("SAVEPOINT apply_move")
	actor := Actor{Name: m.By, Role: "operator"}
	entry, _ := tx.QueueEntry(task.ID)
	check := c.unknownOutcome(task, entry)
	out, err := c.s.changing(tx, actor).transfer(task, Request{Op: "edit", ID: task.ID, Item: m.Card, Set: m.Set, PinReason: m.PinReason})
	if err != nil {
		tx.exec("ROLLBACK TO apply_move")
		out.Next = "Could not move " + task.ID + ": " + err.Error()
	}
	tx.exec("RELEASE apply_move")
	tx.AppendMessage(c.a, Request{ID: task.ID, Recipient: "operator"}, "say", NoticeOf(NoticeGeneric, out.Next, check, ""), c.now)
}

func (t *Tx) movingTasks() []Item {
	return fetchAll[Item](t, "SELECT data FROM items INDEXED BY items_moving WHERE kind='task' AND "+moving+byNumber)
}
