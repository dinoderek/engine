package control

import "strings"

// Priority is optional on the wire. An unset plan is P2 and an unset task
// follows its plan. Only an operator can change scheduling policy.
func priorityChange(a Actor, kind, value string) (string, error) {
	if err := operator(a); err != nil {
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
	if err := operator(a); err != nil {
		return Response{}, err
	}
	item, ok := tx.Item(r.ID)
	if !ok {
		return Response{}, problem(404, "unknown item")
	}
	if item.Version != r.Version {
		return Response{}, problem(409, "version is %d", item.Version)
	}
	if item.State == StateCancelled {
		return Response{}, problem(409, "%s is cancelled", item.ID)
	}
	if r.Item.Kind != "" && item.Kind != r.Item.Kind {
		return Response{}, problem(400, "wrong item kind")
	}
	p, err := priorityChange(a, item.Kind, r.Item.Priority)
	if err != nil {
		return Response{}, err
	}
	// CheckDispatch pins this version until the host answers.
	if at, _ := tx.Attempt(item.Attempt); at.State == "dispatching" && at.Launching {
		return Response{}, problem(409, "launch in progress, retry priority after the host answers")
	}
	item.Priority = p
	item.Version++
	tx.PutItem(item)
	tx.AppendUpdate(a, r, "priority", r.Item.Priority, s.now())
	return Response{Item: &item}, nil
}

func operator(a Actor) error {
	if a.Role != "operator" {
		return problem(403, "this operation requires the operator")
	}
	return nil
}
