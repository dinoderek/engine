package claude

import (
	"fmt"
	"regexp"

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

// remoteLink is the session's Remote Control address as Claude Code draws
// it, in either of two places: the banner's terminal hyperlink whose text is
// /rc, and the hyperlink after its notice that Remote Control is active. An
// address in the conversation, such as a commit's trailer, is in neither.
var remoteLink = regexp.MustCompile(
	`\x1b\]8;[^;\x07\x1b]*;(` + sessionURL + `)[^\x07\x1b]*(?:\x07|\x1b\\)(?:\x1b\[[0-9;]*m)*/rc(?:\x1b\[[0-9;]*m)*\x1b\]8;;` +
		`|/remote-control is active[^\x07]{0,400}?\x1b\]8;[^;\x07\x1b]*;(` + sessionURL + `)`)

const sessionURL = `https://claude\.ai/code/session_[A-Za-z0-9]+`

// Address is the last link of remoteLink.
func (conversations) Address(output []byte) string {
	all := remoteLink.FindAllSubmatch(output, -1)
	if len(all) == 0 {
		return ""
	}
	last := all[len(all)-1]
	return string(last[1]) + string(last[2])
}

// compactingLine is the status line of a compaction under way: a spinner's
// mark, then the words. The conversation's own lines start with another mark.
var compactingLine = regexp.MustCompile(`(?m)^(?:\x1b\[[0-9;]*m|\s)*[·✢✳✶✻✽*](?:\x1b\[[0-9;]*m|\s)*Compacting(?:\x1b\[[0-9;]*m|\s)+conversation`)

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
