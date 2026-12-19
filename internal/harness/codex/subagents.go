package codex

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/harness"
)

var _ harness.SubagentReader = Adapter{}

// finalAnswer marks an agent message that hands a subagent's result back.
const finalAnswer = "Message Type: FINAL_ANSWER"

// Subagents are the subagents a Codex rollout started: each spawn_agent
// call, started at the call and returned at the first final answer an
// agent of its task name sent after it. A rollout names no subagent's own
// transcript.
func (Adapter) Subagents(transcript string) ([]harness.Subagent, error) {
	f, err := os.Open(transcript)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	var out []harness.Subagent
	r := bufio.NewReader(f)
	for {
		line, err := r.ReadBytes('\n')
		var rec rolloutRecord
		if json.Unmarshal(line, &rec) == nil && rec.Type == "response_item" {
			out = rec.subagent(out)
		}
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
	}
}

// rolloutRecord is the part of a rollout line a subagent is read from.
type rolloutRecord struct {
	Timestamp time.Time `json:"timestamp"`
	Type      string    `json:"type"`
	Payload   struct {
		Type      string `json:"type"`
		Name      string `json:"name"`
		CallID    string `json:"call_id"`
		Arguments string `json:"arguments"`
		Author    string `json:"author"`
		Content   []struct {
			Text string `json:"text"`
		} `json:"content"`
	} `json:"payload"`
}

// subagent adds the subagent rec starts to out, or marks the one it
// returns.
func (rec rolloutRecord) subagent(out []harness.Subagent) []harness.Subagent {
	p := rec.Payload
	switch {
	case p.Type == "function_call" && p.Name == "spawn_agent":
		var args struct {
			TaskName string `json:"task_name"`
			Message  string `json:"message"`
		}
		_ = json.Unmarshal([]byte(p.Arguments), &args)
		prompt := args.Message[:min(len(args.Message), harness.MaxSubagentPrompt)]
		return append(out, harness.Subagent{ID: p.CallID, Name: args.TaskName, Prompt: prompt, Started: rec.Timestamp})
	case p.Type == "agent_message" && len(p.Content) > 0 && strings.HasPrefix(p.Content[0].Text, finalAnswer):
		name := path.Base(p.Author)
		for i := range out {
			if out[i].Name == name && out[i].Returned.IsZero() && !rec.Timestamp.Before(out[i].Started) {
				out[i].Returned = rec.Timestamp
				break
			}
		}
	}
	return out
}
