package claude

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/hosts"
)

// Conversations: Claude Code takes a conversation's ID from its launch.
func (a Adapter) Conversations() (harness.Conversations, bool) { return conversations(a), true }

type conversations Adapter

// conversationArgs are the options that open the session on c, or none.
func conversationArgs(c harness.Conversation) string {
	switch {
	case c.ID == "":
		return ""
	case c.Resume:
		return " --resume " + hosts.ShellWord(c.ID)
	case c.From != "":
		return " --resume " + hosts.ShellWord(c.From) + " --fork-session --session-id " + hosts.ShellWord(c.ID)
	}
	return " --session-id " + hosts.ShellWord(c.ID)
}

var uuid = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

// CheckID wants a UUID, the only form --session-id takes.
func (conversations) CheckID(id string) error {
	if !uuid.MatchString(id) {
		return fmt.Errorf("conversation %q is not a lowercase UUID", id)
	}
	return nil
}

// stateDir is where Claude Code keeps its sessions' files.
func (a Adapter) stateDir() string {
	if dir := a.env.Var("CLAUDE_CONFIG_DIR"); dir != "" {
		return dir
	}
	return filepath.Join(a.env.Home, ".claude")
}

// Calling reads what Claude Code sets in the shells of its sessions, in the
// desktop app as in a terminal.
func (c conversations) Calling() string { return c.env.Var("CLAUDE_CODE_SESSION_ID") }

// Dir reads the conversation's transcript, which Claude Code keeps in a
// folder named after the directory it finds the conversation from. Its
// records say where the session was, which a cd changes: the one that gives
// the folder its name is the one to resume in.
func (c conversations) Dir(id string) (string, error) {
	if err := c.CheckID(id); err != nil {
		return "", err
	}
	files, err := filepath.Glob(filepath.Join(Adapter(c).stateDir(), "projects", "*", id+".jsonl"))
	if err != nil {
		return "", err
	}
	if len(files) == 0 {
		return "", fmt.Errorf("this host has no transcript of conversation %s", id)
	}
	if len(files) > 1 {
		return "", fmt.Errorf("this host has several transcripts of conversation %s: %s", id, strings.Join(files, ", "))
	}
	f, err := os.Open(files[0])
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	folder := filepath.Base(filepath.Dir(files[0]))
	for r := bufio.NewReader(f); ; {
		line, err := r.ReadBytes('\n')
		var record struct {
			CWD string `json:"cwd"`
		}
		if json.Unmarshal(line, &record) == nil && filepath.IsAbs(record.CWD) && folderOf(record.CWD, folder) {
			return record.CWD, nil
		}
		if errors.Is(err, io.EOF) {
			return "", fmt.Errorf("the transcript %s does not say where conversation %s was started", files[0], id)
		}
		if err != nil {
			return "", err
		}
	}
}

// folderOf reports whether folder is the project folder of dir. Claude Code
// cuts a long name short and ends it otherwise.
func folderOf(dir, folder string) bool {
	name := notAlphanumeric.ReplaceAllString(dir, "-")
	return name == folder || len(name) > longFolder && strings.HasPrefix(folder, name[:longFolder])
}

const longFolder = 200

// notAlphanumeric is what the name of a project's folder has a dash for.
var notAlphanumeric = regexp.MustCompile(`[^A-Za-z0-9]`)

// address is where the operator opens the live session ag in Claude's apps,
// or "" when it has no Remote Control: Claude Code keeps the remote
// session's ID in its own file for the process. The window shows the address
// too, but so can text in the conversation.
func (a Adapter) address(ag Agent) string {
	data, err := os.ReadFile(filepath.Join(a.stateDir(), "sessions", strconv.Itoa(ag.PID)+".json"))
	var s struct {
		SessionID string `json:"sessionId"`
		Remote    string `json:"bridgeSessionId"`
	}
	if err != nil || json.Unmarshal(data, &s) != nil || s.SessionID != ag.SessionID || !remoteID.MatchString(s.Remote) {
		return ""
	}
	return "https://claude.ai/code/" + s.Remote
}

var remoteID = regexp.MustCompile(`^session_[A-Za-z0-9]+$`)

// compactingLine is the status line of a compaction under way: a spinner's
// mark in the first column, then the words. Text in the conversation is
// indented, or follows another mark.
var compactingLine = regexp.MustCompile(`(?m)^(?:\x1b\[[0-9;]*m)*[·✢✳✶✻✽*](?:\x1b\[[0-9;]*m|\s)*Compacting(?:\x1b\[[0-9;]*m|\s)+conversation`)

func (conversations) Compacting(screen string) bool { return compactingLine.MatchString(screen) }

func (conversations) Compact() string { return "/compact" }

// Clear keeps the window's Remote Control session, and so its address.
func (conversations) Clear() string { return "/clear" }

// CheckDocument wants a page of Claude's own site, where its documents are.
func (conversations) CheckDocument(address string) error {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "https" || u.Host != "claude.ai" || u.User != nil || len(u.Path) < 2 || strings.ContainsFunc(address, unicode.IsSpace) {
		return fmt.Errorf("a document's address starts with https://claude.ai/, not %q", address)
	}
	return nil
}

// agentOn is the live session on the conversation id.
func agentOn(id string, agents []Agent) (Agent, bool) {
	for _, ag := range agents {
		if ag.SessionID == id {
			return ag, true
		}
	}
	return Agent{}, false
}
