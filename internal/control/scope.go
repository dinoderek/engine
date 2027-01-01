package control

import "strings"

// executionOwner is the item a worker's execution runs: its task, its plan for
// a planner, or the stand-in of its assignment.
func executionOwner(tx *Tx, a Actor) Item {
	at, _ := tx.Attempt(a.Attempt)
	return tx.subject(at.Item)
}

// reach is what an actor reads: a session everything of its repository,
// whichever plan or initiative it is of, but what is private to another's
// group, and anyone else everything.
type reach struct {
	all  bool
	repo string
	// session is the initiative or the assignment whose own session the actor
	// is, or "", and plan and initiative are its group. An assignment's session
	// has none, whatever initiative it was asked for: that is its requester's
	// choice, and would open the private texts of any.
	session, plan, initiative string
	name                      string
}

// everything is the operator's and the coordinator's reach.
var everything = reach{all: true}

func reachOf(tx *Tx, a Actor) reach {
	if a.Role != "worker" {
		return everything
	}
	owner := executionOwner(tx, a)
	r := reach{repo: owner.Repo, name: a.Name}
	if owner.Kind == KindInitiative {
		r.session, r.initiative = owner.ID, owner.ID
		return r
	}
	if owner.Kind == KindAssignment {
		r.session = owner.ID
		return r
	}
	r.plan, r.initiative = Root(tx, owner).ID, initiativeOf(tx, owner)
	return r
}

// item reports whether r covers item, which may be one there is not.
func (r reach) item(item Item) bool {
	return r.all || r.repo != "" && (item.Repo == r.repo || item.Kind == "repo" && item.ID == r.repo)
}

// nameOf is the name of the item id, or, to a session, the bare ID of one that
// another repository holds.
func (r reach) nameOf(tx *Tx, id string) string {
	if !r.item(tx.item(id)) {
		return id
	}
	return summaryName(tx, id)
}

// readable reports whether a reads the item id.
func readable(tx *Tx, a Actor, id string) bool { return reachOf(tx, a).item(tx.subject(id)) }

// private reports whether u, about an item that r covers, is withheld: what
// the operator typed in an initiative's conversation, from any session outside
// the initiative, and in an assignment's, from any other session; a notice to
// the operator that can name such a conversation, from all but the one it is
// about; and one of what is left on a host, from any session outside the group
// whose work it is.
func (r reach) private(tx *Tx, u Update, about Item) bool {
	notice := ""
	if u.Recipient == "operator" {
		notice = u.Notice
	}
	typed := u.Kind == KindPaneMessage || u.Kind == KindPaneAnswer
	switch {
	case about.Kind == KindAssignment:
		return r.session != about.ID && (typed || notice == NoticeSession || notice == NoticeCleanup)
	case about.Kind == KindInitiative && typed:
		return r.initiative != about.ID
	case about.Kind == KindInitiative:
		return r.session != about.ID && (notice == NoticeSession || notice == NoticeCleanup)
	case notice == NoticeCleanup:
		plan := Root(tx, about)
		return plan.Kind != "plan" || plan.ID != r.plan && (r.initiative == "" || initiativeOf(tx, about) != r.initiative)
	}
	return false
}

// update reports whether r covers u: what is about an item goes with the
// item, unless it is private, and any other only to who wrote it or what it
// answers.
func (r reach) update(tx *Tx, u Update) bool {
	if r.all {
		return true
	}
	if u.Item != "" {
		about := tx.subject(u.Item)
		return r.item(about) && !r.private(tx, u, about)
	}
	for {
		if u.Author == r.name {
			return true
		}
		parent, ok := tx.Update(u.ReplyTo)
		if !ok || u.ReplyTo >= u.ID {
			return false
		}
		u = parent
	}
}

// shown is u, which r covers, without the address of a document that a round
// presents to the operator, unless the session is of that initiative.
func (r reach) shown(u Update) Update {
	if r.all || u.Kind != kindRound || r.initiative == u.Item {
		return u
	}
	u.Body, _, _ = strings.Cut(u.Body, roundDocument)
	return u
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
