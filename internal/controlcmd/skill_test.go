package controlcmd

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

// skill is a reference an executor reads, on one line.
func skill(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "plugins", "engine", "skills", "engine", "references", name))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(strings.Fields(string(data)), " ")
}

// The server refuses an offered head in relaxed mode, so whatever an
// executor reads about offering one limits it to strict mode, in the same
// sentence, and names the field that says which mode holds.
func TestTheSkillOffersTheTestedHeadOnlyInStrictMode(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"server.md", "delivery.md"} {
		offers := 0
		for sentence := range strings.SplitSeq(skill(t, name), ". ") {
			if !strings.Contains(strings.ToLower(sentence), "the tested head") {
				continue
			}
			offers++
			if !strings.Contains(strings.ToLower(sentence), "strict mode only") {
				t.Errorf("%s offers the tested head in any mode: %s", name, sentence)
			}
		}
		if offers == 0 {
			t.Errorf("%s no longer says when a tested head can be offered", name)
		}
	}
	if !strings.Contains(skill(t, "server.md"), "`behind_mode`, `engine repo show <repo>`") {
		t.Error("server.md does not say how to read the mode")
	}
	// A relaxed plan lands however far behind it is, so it syncs only when
	// the queue hands it back.
	if !strings.Contains(skill(t, "delivery.md"), "If behind, sync privately, in relaxed mode only on `merge-turn`") {
		t.Error("delivery.md has a relaxed plan re-test what the queue would merge")
	}
}

// The skill gives a session both stops as the command takes them.
func TestTheSkillNamesTheStopsTheCommandTakes(t *testing.T) {
	t.Parallel()
	text := skill(t, "stopping.md")
	for command, op := range map[string]string{"engine task stop <task> --why <text>": "task-stop", "engine plan stop <plan> --why <text>": "stop"} {
		if !strings.Contains(text, "`"+command+"`") {
			t.Errorf("the skill does not name %s", command)
		}
		r, err := Parse(strings.Fields(command)[1:], Env{Getenv: func(string) string { return "" }})
		if err != nil || r.Op != op || r.Body != "<text>" {
			t.Errorf("%s: %+v, %v", command, r, err)
		}
	}
}

// The skill gives a session its own move as the command takes it.
func TestTheSkillNamesTheMoveTheCommandTakes(t *testing.T) {
	t.Parallel()
	const move = "engine task move <task> --host <host> --why <text>"
	if !strings.Contains(skill(t, "moving.md"), "`"+move+"`") {
		t.Fatalf("the skill does not name %s", move)
	}
	r, err := Parse(strings.Fields(move)[1:], Env{Getenv: func(string) string { return "" }})
	if err != nil || r.Op != "task-move" || r.Body != "<text>" || r.Move == nil || *r.Move != (control.MoveRequest{Host: "<host>"}) {
		t.Errorf("%s: %+v (move %+v), %v", move, r, r.Move, err)
	}
}

// The scopes and flags the skill names are ones the command and the server
// take, and full is what it asks for where the server takes nothing less.
func TestTheSkillNamesTheEvidenceTheServerTakes(t *testing.T) {
	t.Parallel()
	text := skill(t, "delivery.md")
	scopes := strings.Join([]string{control.ScopeDocs, control.ScopeFocused, control.ScopeFull}, "|")
	if !strings.Contains(text, "--scope <"+scopes+">") || !strings.Contains(Usage, "--scope "+scopes) {
		t.Errorf("the skill and the usage do not both name the scopes %s", scopes)
	}
	_, after, _ := strings.Cut(text, "## After a full pass")
	section, _, _ := strings.Cut(after, "## ")
	for _, want := range []string{"`--scope " + control.ScopeFocused + "`", "`--scope " + control.ScopeDocs + "`", "`TASK_BASE`", "--refresh-base", "only Markdown", "`full_refresh`", "`exclusive`", "`behind_rule`", "full command"} {
		if !strings.Contains(section, want) {
			t.Errorf("what may run less does not name %s: %s", want, section)
		}
	}
	line := regexp.MustCompile(`engine task integrate <task> [^\x60]*`).FindString(text)
	args := regexp.MustCompile(`'[^']*'|\S+`).FindAllString(strings.TrimPrefix(line, "engine "), -1)
	for i, a := range args {
		switch a = strings.Trim(a, "'"); a {
		case "<RFC3339>":
			a = "2026-12-18T10:00:00Z"
		case "<" + scopes + ">":
			a = control.ScopeDocs
		}
		args[i] = a
	}
	r, err := Parse(args, Env{Getenv: func(string) string { return "" }})
	if err != nil || r.Evidence == nil || r.Evidence.Scope != control.ScopeDocs {
		t.Errorf("the skill's command %q: %+v, %v", args, r.Evidence, err)
	}
}

// The skill gives an initiative's session its files' commands as they are.
func TestTheSkillNamesTheDocumentCommands(t *testing.T) {
	t.Parallel()
	text := skill(t, "documents.md")
	for command, op := range map[string]string{"engine initiative load <name>": control.OpLoad, "engine initiative outcomes <name>": control.OpOutcomes, "engine initiative show <name>": control.OpInitiative} {
		c, err := parseInitiative(strings.Fields(command)[2:], nil)
		if !strings.Contains(text, "`"+command+"`") || err != nil || c.Op != op {
			t.Errorf("%s: %+v, %v", command, c, err)
		}
	}
	put := regexp.MustCompile("engine initiative file put [^`]*").FindString(text)
	args := regexp.MustCompile(`"[^"]*"|\S+`).FindAllString(put, -1)
	c, err := parseRecord(recordsOf{}, append(args[2:], "--version", "2"))
	if err != nil || c.req.Op != control.OpFilePut || c.req.File.Name != "<document>" || c.req.File.About == "" || c.req.Version != 2 || !strings.Contains(text, "`--version <n>`") {
		t.Errorf("%s: %+v, %v", put, c.req, err)
	}
}

// Each command that the skill curates with is one the CLI takes.
func TestTheSkillNamesTheCurationCommands(t *testing.T) {
	t.Parallel()
	text := skill(t, "curation.md")
	ops := map[string]bool{}
	for _, command := range regexp.MustCompile("`engine initiative [^`]*`").FindAllString(text, -1) {
		args := strings.Fields(strings.ReplaceAll(strings.Trim(command, "`"), "<n>", "2"))
		for i, a := range args {
			if a == "<finding>" || a == "<number>" {
				args[i] = "3"
			}
		}
		args = args[2:]
		var r control.Request
		var err error
		switch args[0] {
		case "search":
			r, _, err = parseSearch(args[1:])
		case "file":
			var c recordCommand
			c, err = parseRecord(recordsOf{}, args)
			r = c.req
		default:
			var c initiativeCommand
			c, err = parseInitiative(args, nil)
			r = c.Request
		}
		if err != nil {
			t.Errorf("%s: %v", command, err)
		}
		ops[r.Op] = true
	}
	for _, op := range []string{control.OpSearch, control.OpFindingClose, control.OpFileSupersede, control.OpFileUnsupersede, control.OpFileSuperseded} {
		if !ops[op] {
			t.Errorf("the skill has no command for %s", op)
		}
	}
}
