package claude

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/harness"
)

var _ harness.SubagentReader = Adapter{}

// subagentTools are the tool names Claude Code starts a subagent with.
var subagentTools = map[string]bool{"Agent": true, "Task": true}

// endedStatuses are a background task's statuses once it has stopped.
var endedStatuses = map[string]bool{"completed": true, "failed": true, "killed": true, "stopped": true}

// agentID is a subagent's agent ID, which names its transcript file.
var agentID = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// notification is a task notification's task ID and status.
var notification = regexp.MustCompile(`(?s)<task-id>([^<]+)</task-id>.*?<status>([^<]+)</status>`)

// Subagents are the subagents a Claude Code transcript started: each Agent
// (or Task) tool call, started at its call and returned at its tool result,
// or, for one launched in the background, at the first notification that it
// stopped. A subagent's own transcript is the one Claude Code keeps beside
// the session's, under subagents/, when it is there.
func (Adapter) Subagents(transcript string) ([]harness.Subagent, error) {
	f, err := os.Open(transcript)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	s := subagentScan{byCall: map[string]int{}, byAgent: map[string]int{}}
	r := bufio.NewReader(f)
	for {
		line, err := r.ReadBytes('\n')
		var rec agentRecord
		if json.Unmarshal(line, &rec) == nil {
			s.read(rec)
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	dir := filepath.Join(strings.TrimSuffix(transcript, ".jsonl"), "subagents")
	for i, id := range s.agents {
		path := filepath.Join(dir, "agent-"+id+".jsonl")
		if _, err := os.Stat(path); id != "" && err == nil {
			s.out[i].Transcript = path
		}
	}
	return s.out, nil
}

// agentRecord is the part of a transcript line a subagent is read from.
type agentRecord struct {
	Type      string    `json:"type"`
	Timestamp time.Time `json:"timestamp"`
	// Content is a queue operation's text.
	Content    string `json:"content"`
	Attachment struct {
		Type   string `json:"type"`
		Prompt string `json:"prompt"`
		TaskID string `json:"taskId"`
		Status string `json:"status"`
	} `json:"attachment"`
	Message struct {
		Content json.RawMessage `json:"content"`
	} `json:"message"`
	ToolUseResult json.RawMessage `json:"toolUseResult"`
}

// subagentScan is a transcript's subagents as read so far.
type subagentScan struct {
	out []harness.Subagent
	// agents are each subagent's agent ID, when known.
	agents  []string
	byCall  map[string]int
	byAgent map[string]int
}

// read takes one record into the scan.
func (s *subagentScan) read(rec agentRecord) {
	switch rec.Type {
	case "assistant":
		s.calls(rec)
	case "user":
		s.results(rec)
		s.notified(rec.Timestamp, string(rec.Message.Content))
	case "queue-operation":
		s.notified(rec.Timestamp, rec.Content)
	case "attachment":
		s.notified(rec.Timestamp, rec.Attachment.Prompt)
		if rec.Attachment.Type == "task_status" && endedStatuses[rec.Attachment.Status] {
			s.returned(rec.Attachment.TaskID, rec.Timestamp)
		}
	}
}

// contentBlock is one block of a message's content.
type contentBlock struct {
	Type      string `json:"type"`
	ID        string `json:"id"`
	Name      string `json:"name"`
	ToolUseID string `json:"tool_use_id"`
	Input     struct {
		Description string `json:"description"`
		Prompt      string `json:"prompt"`
	} `json:"input"`
}

// blocks are a message's content blocks, or none when it is text.
func blocks(content json.RawMessage) []contentBlock {
	var out []contentBlock
	_ = json.Unmarshal(content, &out)
	return out
}

// calls starts a subagent for each subagent tool call in rec.
func (s *subagentScan) calls(rec agentRecord) {
	for _, b := range blocks(rec.Message.Content) {
		if b.Type != "tool_use" || !subagentTools[b.Name] {
			continue
		}
		if _, seen := s.byCall[b.ID]; seen || b.ID == "" {
			continue
		}
		s.byCall[b.ID] = len(s.out)
		prompt := b.Input.Prompt[:min(len(b.Input.Prompt), harness.MaxSubagentPrompt)]
		s.out = append(s.out, harness.Subagent{ID: b.ID, Name: b.Input.Description, Prompt: prompt, Started: rec.Timestamp})
		s.agents = append(s.agents, "")
	}
}

// results reads a subagent call's tool result: its agent ID, and, unless it
// was launched in the background, its return.
func (s *subagentScan) results(rec agentRecord) {
	for _, b := range blocks(rec.Message.Content) {
		i, ok := s.byCall[b.ToolUseID]
		if b.Type != "tool_result" || !ok {
			continue
		}
		var res struct {
			AgentID string `json:"agentId"`
			Status  string `json:"status"`
			Async   bool   `json:"isAsync"`
		}
		_ = json.Unmarshal(rec.ToolUseResult, &res)
		if agentID.MatchString(res.AgentID) {
			s.agents[i] = res.AgentID
			s.byAgent[res.AgentID] = i
		}
		if !res.Async && res.Status != "async_launched" {
			s.returnedAt(i, rec.Timestamp)
		}
	}
}

// notified reads a task notification in text: a background subagent that
// stopped returns then.
func (s *subagentScan) notified(at time.Time, text string) {
	if !strings.Contains(text, "<task-notification>") {
		return
	}
	for _, m := range notification.FindAllStringSubmatch(text, -1) {
		if endedStatuses[strings.TrimSpace(m[2])] {
			s.returned(strings.TrimSpace(m[1]), at)
		}
	}
}

// returned marks the subagent with agent ID id returned at, unless it had.
func (s *subagentScan) returned(id string, at time.Time) {
	if i, ok := s.byAgent[id]; ok {
		s.returnedAt(i, at)
	}
}

// returnedAt marks subagent i returned at, unless it had.
func (s *subagentScan) returnedAt(i int, at time.Time) {
	if s.out[i].Returned.IsZero() && !at.IsZero() {
		s.out[i].Returned = at
	}
}
