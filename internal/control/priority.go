package control

import (
	"cmp"
	"strings"
)

// Priority is optional on the wire. An unset plan is P2 and an unset task
// follows its plan.
func priorityChange(a Actor, kind, value string) (string, error) {
	if err := manages(a); err != nil {
		return "", err
	}
	if kind == "task" && strings.EqualFold(value, "inherit") {
		return "", nil
	}
	if kind == "task" || kind == "plan" {
		switch p := strings.ToUpper(value); p {
		case "P0", "P1", "P2":
			return p, nil
		}
	}
	return "", problem(400, "expected P0, P1 or P2 on a plan or task, or inherit on a task")
}

func (s Service) prioritize(tx *Tx, a Actor, r Request) (Response, error) {
	if err := manages(a); err != nil {
		return Response{}, err
	}
	item, ok := tx.Item(r.ID)
	if !ok {
		return Response{}, problem(404, "unknown item")
	}
	if a.Role == "worker" && r.Version == 0 {
		return Response{}, problem(409, "version is %d: a session names the version it read", item.Version)
	}
	if err := cmp.Or(given(r, item), openWork(tx, a, item)); err != nil {
		return Response{}, err
	}
	if item.State == StateCancelled {
		return Response{}, problem(409, "%s is dropped", item.ID)
	}
	if r.Item.Kind != "" && item.Kind != r.Item.Kind {
		return Response{}, problem(400, "wrong item kind")
	}
	p, err := priorityChange(a, item.Kind, r.Item.Priority)
	if err != nil {
		return Response{}, err
	}
	if err := launchPinned(tx, item, "priority"); err != nil {
		return Response{}, err
	}
	was := item
	item.Priority = p
	item.Version++
	tx.PutItem(item)
	tx.AppendUpdate(a, r, "priority", r.Item.Priority, s.now())
	s.tellEdited(tx, a, Root(tx, item), was, item)
	return Response{Item: &item}, nil
}

func operator(a Actor) error {
	if a.Role != "operator" {
		return problem(403, "this operation requires the operator")
	}
	return nil
}
