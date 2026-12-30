package control

import "strings"

// executionOwner is the item a worker's execution runs: its task, or its
// plan for a planner.
func executionOwner(tx *Tx, a Actor) Item {
	at, _ := tx.Attempt(a.Attempt)
	owner, _ := tx.Item(at.Item)
	return owner
}

// reach is what an actor reads: a session everything of its repository,
// whichever plan or initiative it is of, and anyone else everything.
type reach struct {
	all  bool
	repo string
	// session is the initiative whose own session the actor is, or "".
	session string
	name    string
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
		r.session = owner.ID
	}
	return r
}

// item reports whether r covers item, which may be one there is not.
func (r reach) item(item Item) bool {
	return r.all || r.repo != "" && (item.Repo == r.repo || item.Kind == "repo" && item.ID == r.repo)
}

// readable reports whether a reads the item id.
func readable(tx *Tx, a Actor, id string) bool { return reachOf(tx, a).item(tx.item(id)) }

// privateNotice reports whether u is a notice to the operator on an
// initiative that can name a conversation of theirs or its directory.
func privateNotice(u Update, about Item) bool {
	return about.Kind == KindInitiative && u.Recipient == "operator" && (u.Notice == NoticeSession || u.Notice == NoticeCleanup)
}

// update reports whether r covers u: what is about an item goes with the
// item, but for a notice private to its session, and any other only to who
// wrote it or what it answers.
func (r reach) update(tx *Tx, u Update) bool {
	if r.all {
		return true
	}
	if u.Item != "" {
		about := tx.item(u.Item)
		return r.item(about) && (r.session == about.ID || !privateNotice(u, about))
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
func (r reach) shown(tx *Tx, a Actor, u Update) Update {
	if r.all || u.Kind != kindRound || r.session == u.Item || initiativeOf(tx, executionOwner(tx, a)) == u.Item {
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
