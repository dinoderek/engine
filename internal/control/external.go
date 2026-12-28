package control

import (
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

func (s Service) completeExternal(tx *Tx, a Actor, r Request) (Response, error) {
	if err := operator(a); err != nil {
		return Response{}, err
	}
	item, ok := tx.Item(r.ID)
	if !ok {
		return Response{}, problem(404, "unknown task")
	}
	if item.Kind != "task" {
		return Response{}, problem(400, "external completion requires a task")
	}
	if item.Version != r.Version {
		return Response{}, problem(409, "version is %d", item.Version)
	}
	if EffectiveDelivery(Root(tx, item)) == DeliveryPlan {
		return Response{}, problem(409, "%s is in plan delivery: only its integration completes a task, or the operator's engine task override", item.Plan)
	}
	if active(tx, item) || !slices.Contains([]string{"todo", "failed"}, item.State) {
		return Response{}, problem(409, "external completion requires an inactive, unfinished task without a hard stop")
	}
	if OwnQuestion(tx, item.ID) > 0 {
		return Response{}, problem(409, "operator question is unresolved")
	}
	if !completionPR(r.Item.PR, tx.item(item.Repo).Slug) {
		return Response{}, problem(400, "a GitHub PR URL for this repository is required")
	}
	item.State, item.PR = "done", r.Item.PR
	item.Version++
	tx.PutItem(item)
	tx.AppendUpdate(a, r, "complete-external", fmt.Sprintf("done: %s (version %d)", item.PR, item.Version), s.now())
	return Response{Item: &item}, nil
}

func completionPR(raw, slug string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host != "github.com" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	prefix := "/" + slug + "/pull/"
	if !strings.HasPrefix(u.Path, prefix) {
		return false
	}
	number := strings.TrimPrefix(u.Path, prefix)
	n, err := strconv.Atoi(number)
	return err == nil && n > 0 && strconv.Itoa(n) == number && u.RawPath == ""
}
