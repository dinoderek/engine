package control

const oneShotBody = "One-shot. Follow the operator's task card and repository rules."

func (s Service) do(tx *Tx, a Actor, r Request) (Response, error) {
	if err := operator(a); err != nil {
		return Response{}, err
	}
	if issues := CardProblems(r.Item.Body); len(issues) > 0 {
		return Response{}, problem(400, "%s", issues[0])
	}
	if r.Item.Plan != "" || len(r.Item.Depends) > 0 {
		return Response{}, problem(400, "use --after for one-shot prerequisites")
	}
	return s.singleTask(tx, a, r, oneShotBody)
}

// singleTask is also the repair path. Only do supplies an operator card.
// Mark the plan after inserting its only child so ordinary creates cannot add more.
func (s Service) singleTask(tx *Tx, a Actor, r Request, body string) (Response, error) {
	i := r.Item
	plan, err := s.create(tx, a, Request{Item: Item{Kind: "plan", Repo: i.Repo, Delivery: DeliveryTask, Title: i.Title, Body: body, Word: i.Word}})
	if err != nil {
		return Response{}, err
	}
	p := plan.Item
	r.Item.Kind, r.Item.Plan, r.Item.After = "task", p.ID, nil
	task, err := s.create(tx, a, r)
	if err != nil {
		return Response{}, err
	}
	p.OneShot = r.Op == "do"
	return task, s.startSingle(tx, a, p, task.Item.ID, i.After)
}

func (s Service) startSingle(tx *Tx, a Actor, p *Item, id string, after []string) error {
	if len(after) > 0 {
		if err := setAfter(tx, p, after); err != nil {
			return err
		}
	}
	p.State, p.ApprovedVersion, p.Coordinating = "approved", p.Version, len(p.After) == 0

	note := "Repository follow-ups enabled, coordinating repair "
	switch {
	case p.OneShot && a.Role == "worker":
		note = "Approved in its former plan, now a one-shot: "
	case p.OneShot:
		note = "Operator approved one-shot "
	}
	if a.Role == "worker" {
		p.SessionAfter = p.After
	}
	p.Version++
	tx.PutItem(*p)
	tx.AppendUpdate(a, Request{ID: p.ID}, "approve", note+id, s.now())
	return nil
}
