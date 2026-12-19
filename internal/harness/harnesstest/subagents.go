package harnesstest

import (
	"os"

	"github.com/dinoderek/engine/internal/harness"
)

var _ harness.SubagentReader = (*Fake)(nil)

// Subagents are the fake's Agents, once the transcript is there to read.
func (f *Fake) Subagents(transcript string) ([]harness.Subagent, error) {
	if _, err := os.Stat(transcript); err != nil {
		return nil, err
	}
	return f.Agents, nil
}
