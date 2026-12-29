package control

import "slices"

// executionOwner is the item a worker's execution runs: its task, or its
// plan for a planner.
func executionOwner(tx *Tx, a Actor) Item {
	at, _ := tx.Attempt(a.Attempt)
	owner, _ := tx.Item(at.Item)
	return owner
}

func readable(tx *Tx, a Actor, id string) bool {
	if a.Role != "worker" {
		return true
	}
	owner := executionOwner(tx, a)
	if id == owner.ID || id == owner.Repo || id == owner.Plan {
		return true
	}
	if owner.Kind == KindInitiative {
		return sessionReads(tx, owner, id)
	}
	item, _ := tx.Item(id)
	if item.Kind == KindInitiative {
		return id == initiativeOf(tx, owner)
	}
	if owner.Kind == "plan" && item.Plan == owner.ID {
		return true
	}
	return dependencyReadable(tx, owner, id)
}

// cardReadable reports whether a reads the card id: whatever it reads, and, for
// a task, the other cards of its plan, but not their threads and records.
func cardReadable(tx *Tx, a Actor, id string) bool {
	if readable(tx, a, id) {
		return true
	}
	_, sibling := planTask(tx, a, tx.item(id).Plan)
	return sibling
}

// sessionReads reports whether the session of the initiative owner reads id:
// one of its plans or ideas, a card of one, or what one of them depends on.
func sessionReads(tx *Tx, owner Item, id string) bool {
	if initiativeOf(tx, tx.item(id)) == owner.ID {
		return true
	}
	return slices.ContainsFunc(tx.PlansOfInitiative(owner.ID), func(p Item) bool { return dependencyReadable(tx, p, id) })
}

func dependencyReadable(tx *Tx, owner Item, id string) bool {
	pending := append([]string{}, owner.Depends...)
	if owner.Kind == "plan" {
		for _, t := range tx.ItemsOfPlan(owner.ID) {
			pending = append(pending, t.Depends...)
		}
	}
	seen := map[string]bool{}
	for len(pending) > 0 {
		next := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if next == id {
			return true
		}
		if seen[next] {
			continue
		}
		seen[next] = true
		dep, _ := tx.Item(next)
		pending = append(pending, dep.Depends...)
	}
	return false
}

func readableUpdate(tx *Tx, a Actor, u Update) bool {
	if a.Role != "worker" {
		return true
	}
	if u.Item != "" {
		// Session notices can contain a private conversation link.
		if u.Notice == NoticeSession && u.Recipient == "operator" && initiativeID(tx, u.Item) {
			return initiativeSession(tx, a).ID == u.Item
		}
		return readable(tx, a, u.Item)
	}
	for {
		if u.Author == a.Name {
			return true
		}
		parent, ok := tx.Update(u.ReplyTo)
		if !ok || u.ReplyTo >= u.ID {
			return false
		}
		u = parent
	}
}

// Number is the unique numeric identity shared with host worktree naming.
func Number(id string) int {
	var n int
	if len(id) > 1 {
		for _, c := range id[1:] {
			if c < '0' || c > '9' {
				return 0
			}
			n = n*10 + int(c-'0')
		}
	}
	return n
}
