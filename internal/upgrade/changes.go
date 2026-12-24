package upgrade

import (
	"encoding/json"
	"io"
	"strings"
	"unicode"

	"github.com/dinoderek/engine/internal/session"
	"github.com/dinoderek/engine/internal/setup"
)

// Changes is what an upgrade brings the server's engine: its commits before
// and after, and the changes of the default branch between them.
type Changes struct {
	// Before is empty when the preflight read no commit.
	Before, After string
	// Titles are the newest maxTitles changes, newest first, and Total how
	// many there are. Both are empty when they could not be read.
	Titles []string
	Total  int
}

// The most titles read, and the most characters kept of each: what the
// server takes.
const (
	maxTitles    = 50
	maxTitleLine = 200
)

// changesQuery cuts GitHub's comparison, whose commits run oldest first and
// end at the newest, to what Changes holds.
const changesQuery = `{before: .base_commit.sha, total: .total_commits, titles: [.commits[-50:][].commit.message | split("\n")[0]] | reverse}`

// readChanges reads what the run changes, before the server is stopped. The
// titles are for reports only: a failure to read them is a note, and the
// upgrade goes on.
func (f *fleet) readChanges(out io.Writer) {
	before := f.results[f.server.Name].commit
	f.changes = Changes{Before: before, After: f.commit}
	switch {
	case before == "":
		return
	case strings.HasPrefix(f.commit, before):
		f.changes.Before = f.commit
		return
	}
	timing := f.timing(f.caller.Name)
	timing.Repo = setup.EngineRepo
	finish := timing.Begin("read upgrade's changes", "")
	reply, err := f.d.GH("", nil, "gh", "api", "repos/"+setup.EngineRepo+"/compare/"+before+"..."+f.commit, "--jq", changesQuery)
	var read struct {
		Before string   `json:"before"`
		Total  int      `json:"total"`
		Titles []string `json:"titles"`
	}
	if err == nil {
		err = json.Unmarshal([]byte(reply), &read)
	}
	finish("ok", err)
	if err != nil {
		f.note(out, "the titles of its changes could not be read: %v", session.TimedError("read upgrade's changes", err))
		return
	}
	if fullSHA.MatchString(read.Before) {
		f.changes.Before = read.Before
	}
	for _, title := range read.Titles[:min(len(read.Titles), maxTitles)] {
		f.changes.Titles = append(f.changes.Titles, cutTitle(title))
	}
	f.changes.Total = max(read.Total, len(f.changes.Titles))
}

// cutTitle is a commit's title as one line of at most maxTitleLine
// characters.
func cutTitle(title string) string {
	line := []rune(strings.Join(strings.FieldsFunc(title, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " "))
	if len(line) > maxTitleLine {
		line = append(line[:maxTitleLine-1], '…')
	}
	return string(line)
}
