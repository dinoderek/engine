package control

// hostLogSchema indexes the notices about each host, which the host's log
// reads newest first. It never parses a row that is not JSON, so such a row
// stays writable.
const hostLogSchema = "CREATE INDEX IF NOT EXISTS updates_host ON updates(" + noticeHost + ", id) WHERE " + noticeHost + " IS NOT NULL;\n"

const noticeHost = "CASE WHEN json_valid(data) THEN json_extract(data, '$.host') END"

// hostLogPage is how many notices one read of a host's log returns.
const hostLogPage = 200

// HostLog are the newest notices about host, newest first, numbered below
// before unless it is 0. Its fleet questions are the inbox's, not the log's.
func (t *Tx) HostLog(host string, before int) []Update {
	below := ""
	if before > 0 {
		below = " AND id<?2"
	}
	return fetchAll[Update](t, "SELECT data FROM updates WHERE "+noticeHost+" IS NOT NULL AND "+noticeHost+"=?1"+below+
		" AND NOT requires_reply AND "+live("item")+" ORDER BY id DESC LIMIT ?3", host, before, hostLogPage)
}

// hostLog is the host-log op: what the coordinator noted about host r.ID.
func hostLog(tx *Tx, a Actor, r Request) (Response, error) {
	if err := operator(a); err != nil {
		return Response{}, err
	}
	if r.ID == "" {
		return Response{}, problem(400, "host-log names a host")
	}
	return Response{Updates: tx.HostLog(r.ID, r.Before)}, nil
}

// hostField refuses a notice's host on any request but the coordinator's
// host notice, and a host notice without one: no log would show it.
func hostField(a Actor, r Request) error {
	about := r.Op == "say" && a.Role == "coordinator" && NoticeClass(r.Notice) == ClassHost
	switch {
	case r.Host != "" && !about:
		return problem(400, "only the coordinator's host notice names a host")
	case r.Host == "" && about:
		return problem(400, "a host notice names its host")
	}
	return nil
}
