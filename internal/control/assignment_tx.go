package control

// assignmentSchema creates, when absent, the assignments and the work each is
// for. num is the number in its ID, and request the requester and key that
// spawned it, which find it again however much later, with the digest of what
// was asked.
const assignmentSchema = `CREATE TABLE IF NOT EXISTS assignments (
 num INTEGER PRIMARY KEY, request TEXT NOT NULL UNIQUE, digest TEXT NOT NULL, repo TEXT NOT NULL,
 initiative TEXT NOT NULL, requester TEXT NOT NULL, state TEXT NOT NULL, data TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS assignments_repo ON assignments(repo);
CREATE INDEX IF NOT EXISTS assignments_initiative ON assignments(initiative);
CREATE INDEX IF NOT EXISTS assignments_requester ON assignments(requester);
CREATE INDEX IF NOT EXISTS assignments_state ON assignments(state);
CREATE TABLE IF NOT EXISTS assignment_work (work TEXT NOT NULL, assignment INTEGER NOT NULL, PRIMARY KEY(work, assignment)) WITHOUT ROWID;
`

// Assignment is the assignment with this ID. An ID of anything else costs no
// query.
func (t *Tx) Assignment(id string) (Assignment, bool) {
	if !assignmentRef.MatchString(id) {
		return Assignment{}, false
	}
	return fetch[Assignment](t, "SELECT data FROM assignments WHERE num=?", Number(id))
}

// AssignmentsByID are the assignments among ids, keyed by ID.
func (t *Tx) AssignmentsByID(ids []string) map[string]Assignment {
	var nums []int
	for _, id := range ids {
		if assignmentRef.MatchString(id) {
			nums = append(nums, Number(id))
		}
	}
	out := map[string]Assignment{}
	if len(nums) == 0 {
		return out
	}
	for _, as := range fetchAll[Assignment](t, "SELECT data FROM assignments WHERE num IN (SELECT value FROM json_each(?))", idList(nums)) {
		out[as.ID] = as
	}
	return out
}

// requested is the assignment that request spawned, and whether it asked for
// what digest is of.
func (t *Tx) requested(request, digest string) (as Assignment, same, ok bool) {
	as, ok = fetch[Assignment](t, "SELECT data FROM assignments WHERE request=?", request)
	if ok {
		_, same = fetch[Assignment](t, "SELECT data FROM assignments WHERE request=? AND digest=?", request, digest)
	}
	return as, same, ok
}

// assignmentRow is a row of a list: the record without its long texts.
const assignmentRow = "SELECT json_remove(data, '$.deliverable', '$.constraints', '$.brief', '$.checkpoint', '$.result') FROM assignments WHERE "

// assignmentsUnder are the assignments numbered above after, oldest first, at
// most assignmentPage and one, which tells that there are more: those of a repository; those that a session of any other
// item or assignment asked for, that belong to it or that are for it; or, under
// none, every one. An empty state matches each.
func (t *Tx) assignmentsUnder(under Item, state string, after int) []Assignment {
	where := "num IN (SELECT num FROM assignments WHERE requester=?1 UNION SELECT num FROM assignments WHERE initiative=?1" +
		" UNION SELECT assignment FROM assignment_work WHERE work=?1)"
	switch {
	case under.Kind == "repo":
		where = "repo=?1"
	case under.ID == "" && state != "":
		return fetchAll[Assignment](t, assignmentRow+"state=?1 AND num>?2 ORDER BY num LIMIT ?3", state, after, assignmentPage+1)
	case under.ID == "":
		return fetchAll[Assignment](t, assignmentRow+"num>?1 ORDER BY num LIMIT ?2", after, assignmentPage+1)
	}
	return fetchAll[Assignment](t, assignmentRow+where+" AND num>?2 AND (?3='' OR state=?3) ORDER BY num LIMIT ?4", under.ID, after, state, assignmentPage+1)
}

// addAssignment stores the new assignment as, which request spawned.
func (t *Tx) addAssignment(as Assignment, request, digest string) {
	t.mustWrite()
	t.exec("INSERT INTO assignments(num,request,digest,repo,initiative,requester,state,data) VALUES(?,?,?,?,?,?,?,?)",
		Number(as.ID), request, digest, as.Repo, as.Initiative, as.Requester.ID, as.State, t.encode(as))
	for _, id := range as.Work {
		t.exec("INSERT INTO assignment_work(work,assignment) VALUES(?,?)", id, Number(as.ID))
	}
}

// putAssignment stores what changed of as: its place and ancestry never do.
func (t *Tx) putAssignment(as Assignment) {
	t.mustWrite()
	t.exec("UPDATE assignments SET state=?, data=? WHERE num=?", as.State, t.encode(as), Number(as.ID))
}

// childrenOf are the rows of the assignments that the session of id asked for,
// those not ended first, then the newest, at most limit.
func (t *Tx) childrenOf(id string, limit int) []Assignment {
	const live = "state IN ('" + AssignmentQueued + "','" + AssignmentRunning + "','" + AssignmentWaiting + "')"
	out := fetchAll[Assignment](t, assignmentRow+"requester=? AND "+live+" ORDER BY num DESC LIMIT ?", id, limit)
	return append(out, fetchAll[Assignment](t, assignmentRow+"requester=? AND NOT "+live+" ORDER BY num DESC LIMIT ?", id, limit-len(out))...)
}

// under are the assignments below id, however deep, each after the one whose
// session asked for it. An ended one is there too, as what it asked for goes on.
func (t *Tx) under(id string) []Assignment {
	out := fetchAll[Assignment](t, "SELECT data FROM assignments WHERE requester=? ORDER BY num", id)
	for i := 0; i < len(out); i++ {
		out = append(out, fetchAll[Assignment](t, "SELECT data FROM assignments WHERE requester=? ORDER BY num", out[i].ID)...)
	}
	return out
}
