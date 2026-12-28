package claude

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/harness"
)

// Prompts are the prompts in a Claude Code transcript: its user records
// that are not tool results, whose content is the submitted text or its
// text blocks, and its queued commands, which the harness delivers between
// turns. A meta record, or one whose origin is not a person, such as a
// subagent's hand-back or a task notification, is injected; a hand-back's
// text is its agent-message, without the frame the harness wraps it in.
func (hooks) Prompts(transcript string) ([]harness.Prompt, error) {
	f, err := os.Open(transcript)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	var prompts []harness.Prompt
	var q queue
	r := bufio.NewReader(f)
	for {
		line, err := r.ReadBytes('\n')
		if p, ok := q.prompt(line); ok {
			prompts = append(prompts, p)
		}
		if errors.Is(err, io.EOF) {
			return prompts, nil
		}
		if err != nil {
			return nil, err
		}
	}
}

// humanOrigin is the origin kind of a turn a person submitted; a record
// with no origin predates the field and is a person's too.
const humanOrigin = "human"

// origin is who a transcript record says submitted its turn.
type origin struct {
	Kind string `json:"kind"`
}

func (o origin) human() bool { return o.Kind == "" || o.Kind == humanOrigin }

// record is the part of a transcript line a prompt is read from.
type record struct {
	Type      string `json:"type"`
	Timestamp string `json:"timestamp"`
	// Operation is what a queue-operation record did to the queue, with the
	// text in Content if it says, and Source where a user record's text came
	// from.
	Operation string          `json:"operation"`
	Content   json.RawMessage `json:"content"`
	Source    string          `json:"promptSource"`
	Meta      bool            `json:"isMeta"`
	Origin    origin          `json:"origin"`
	Message   struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	} `json:"message"`
	Attachment struct {
		Type   string `json:"type"`
		Prompt string `json:"prompt"`
		// Timestamp is when it was queued.
		Timestamp string `json:"timestamp"`
		Origin    origin `json:"origin"`
	} `json:"attachment"`
}

// The sources of a person's text: entered at rest, and so submitted at once, or
// through the queue, an app's always. A record with no source, such as a
// compaction's summary or an interruption, is no text that waited.
const (
	typedSource  = "typed"
	queuedSource = "queued"
	sdkSource    = "sdk"
)

// queue holds when each text of a person's that waits for its turn was
// entered, oldest first. An entry stays until the record of its turn: between
// leaving the queue and that record another may enter.
type queue []time.Time

// notices open the texts that the harness and its agents queue. They leave the
// queue in ways of their own, some never, so they date nothing.
var notices = []string{"<task-notification", "<agent-message"}

func (q *queue) changed(rec record) {
	text, _ := promptText(rec.Content)
	if slices.ContainsFunc(notices, func(n string) bool { return strings.HasPrefix(text, n) }) {
		return
	}
	switch rec.Operation {
	case "enqueue":
		*q = append(*q, stamp(rec.Timestamp))
	case "remove":
		// Which one is not said. Without the newest, what stays is dated too
		// early if anything, never too late.
		if n := len(*q); n > 0 {
			*q = (*q)[:n-1]
		}
	}
}

// rest drops what cannot have waited at at, when the harness was at rest. What
// entered since stays, though the record of the turn at at may follow it.
func (q *queue) rest(at time.Time) {
	*q = slices.DeleteFunc(*q, func(entry time.Time) bool { return !entry.After(at) })
}

// next takes the oldest entry, zero when there is none.
func (q *queue) next() time.Time {
	if len(*q) == 0 {
		return time.Time{}
	}
	at := (*q)[0]
	*q = (*q)[1:]
	return at
}

// stamp reads a record's time, zero when it has none.
func stamp(text string) time.Time {
	at, _ := time.Parse(time.RFC3339, text)
	return at
}

// prompt is the prompt a transcript line records, if it records one.
func (q *queue) prompt(line []byte) (harness.Prompt, bool) {
	if !bytes.Contains(line, []byte(`"user"`)) && !bytes.Contains(line, []byte(`"queued_command"`)) && !bytes.Contains(line, []byte(`"queue-operation"`)) {
		return harness.Prompt{}, false
	}
	var rec record
	if json.Unmarshal(line, &rec) != nil {
		return harness.Prompt{}, false
	}
	switch {
	case rec.Type == "queue-operation":
		q.changed(rec)
		return harness.Prompt{}, false
	case rec.Type == "attachment" && rec.Attachment.Type == "queued_command" && rec.Attachment.Prompt != "":
		if !rec.Attachment.Origin.human() {
			return harness.Prompt{Text: rec.Attachment.Prompt, Injected: true}, true
		}
		return harness.Prompt{Text: rec.Attachment.Prompt, Entered: stamp(rec.Attachment.Timestamp)}, true
	case rec.Type != "user" || rec.Message.Role != "user":
		return harness.Prompt{}, false
	}
	text, ok := promptText(rec.Message.Content)
	injected := rec.Meta || !rec.Origin.human()
	if injected {
		return harness.Prompt{Text: agentMessage(text), Injected: true}, ok
	}
	if !ok {
		return harness.Prompt{}, false
	}
	p := harness.Prompt{Text: text}
	switch rec.Source {
	case typedSource:
		p.Entered = stamp(rec.Timestamp)
		q.rest(p.Entered)
	case queuedSource, sdkSource:
		p.Entered = q.next()
	}
	return p, true
}

// agentMessage is the agent-message element of a peer's turn, which the
// harness frames with notes of its own, or text when it holds none.
func agentMessage(text string) string {
	const open, end = "<agent-message", "</agent-message>"
	i, j := strings.Index(text, open), strings.LastIndex(text, end)
	if i < 0 || j < i {
		return text
	}
	return text[i : j+len(end)]
}

// promptText is the text of a user record's content: a string, or its text
// blocks; a tool result is no prompt.
func promptText(content json.RawMessage) (string, bool) {
	var text string
	if json.Unmarshal(content, &text) == nil {
		return text, true
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(content, &blocks) != nil {
		return "", false
	}
	var parts []string
	for _, b := range blocks {
		switch b.Type {
		case "tool_result":
			return "", false
		case "text":
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n"), len(parts) > 0
}
