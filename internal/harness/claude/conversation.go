package claude

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"

	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/hosts"
)

// Conversations: Claude Code takes a conversation's ID from its launch.
func (Adapter) Conversations() (harness.Conversations, bool) { return conversations{}, true }

type conversations struct{}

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

// address is where the operator opens the live session ag in Claude's apps,
// or "" when it has no Remote Control: Claude Code keeps the remote
// session's ID in its own file for the process. The window shows the address
// too, but so can text in the conversation.
func (a Adapter) address(ag Agent) string {
	dir := a.env.Var("CLAUDE_CONFIG_DIR")
	if dir == "" {
		dir = filepath.Join(a.env.Home, ".claude")
	}
	data, err := os.ReadFile(filepath.Join(dir, "sessions", strconv.Itoa(ag.PID)+".json"))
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

// agentOn is the live session on the conversation id.
func agentOn(id string, agents []Agent) (Agent, bool) {
	for _, ag := range agents {
		if ag.SessionID == id {
			return ag, true
		}
	}
	return Agent{}, false
}
