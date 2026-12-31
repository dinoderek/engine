package control

import (
	"cmp"
	"strings"
)

func validateCreation(tx *Tx, a Actor, item Item) error {
	if item.Short != "" || item.OneShot {
		return problem(400, "short and one_shot are server-owned on creation")
	}
	if item.Word != "" && (item.Kind == "repo" || !wordPattern.MatchString(item.Word)) {
		return problem(400, "invalid naming fields: word must be 2–16 lowercase letters or digits")
	}
	if item.Initiative != nil && (item.Kind != "plan" || manages(a) != nil) {
		return problem(400, "only the operator or a session links to an initiative, and only a plan")
	}
	if item.Initiative != nil && item.Initiative.ID == "" {
		return problem(400, "a plan's link names its initiative")
	}
	switch item.Kind {
	case "repo":
		if err := operator(a); err != nil {
			return err
		}
		if !validSlug(item.Slug) || item.Remote == "" || strings.HasPrefix(item.Remote, "-") {
			return problem(400, "repository requires an owner/name slug and a remote")
		}
		if _, taken := tx.RepoBySlug(item.Slug); taken {
			return problem(409, "repository slug already exists")
		}
	case "plan", "task":
		return cmp.Or(validateWork(tx, item), sessionCreates(tx, a, item))
	default:
		return problem(400, "kind must be repo, initiative, plan or task")
	}
	return nil
}

// validateWork checks a new plan or task: a task belongs to an unfinished
// plan in its repository.
func validateWork(tx *Tx, item Item) error {
	repo, ok := tx.Item(item.Repo)
	if !ok || repo.Kind != "repo" {
		return problem(400, "unknown repository")
	}
	if item.Kind == "task" && item.Plan == "" {
		return problem(400, "a task requires its plan; build one task outside a plan with the build skill")
	}
	if item.Plan != "" {
		parent, ok := tx.Item(item.Plan)
		if !ok || parent.Kind != "plan" || parent.Repo != item.Repo || item.Kind != "task" || Closed(parent.State) || parent.Dropped != nil || parent.OneShot {
			return problem(400, "invalid parent plan")
		}
		if err := workable(tx, parent); err != nil {
			return err
		}
	}
	return nil
}
