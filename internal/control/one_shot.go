package control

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
	return s.singleTask(tx, a, r, "One-shot. Follow the operator's task card and repository rules.")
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
	if len(i.After) > 0 {
		if err := setAfter(tx, p, i.After); err != nil {
			return Response{}, err
		}
	}
	p.State, p.ApprovedVersion, p.Coordinating = "approved", p.Version, len(p.After) == 0
	p.OneShot = r.Op == "do"
	note := "Repository follow-ups enabled, coordinating repair "
	if p.OneShot {
		note = "Operator approved one-shot "
	}
	p.Version++
	tx.PutItem(*p)
	tx.AppendUpdate(a, Request{ID: p.ID}, "approve", note+task.Item.ID, s.now())
	return task, nil
}

func (s Service) cancelTask(tx *Tx, a Actor, r Request) (Response, error) {
	if err := operator(a); err != nil {
		return Response{}, err
	}
	t, ok := tx.Item(r.ID)
	if !ok || t.Kind != "task" {
		return Response{}, problem(404, "unknown task")
	}
	p := tx.item(t.Plan)
	if !p.OneShot {
		return Response{}, problem(400, "cancel a planned task through its plan")
	}
	if t.Version != r.Version {
		return Response{}, problem(409, "version is %d", t.Version)
	}
	if _, err := s.cancel(tx, a, Request{ID: p.ID, Version: p.Version}); err != nil {
		return Response{}, err
	}
	return get(tx, t.ID)
}
