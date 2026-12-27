// This file is the main conversation of a window engine keeps open for an
// initiative. Its run directory names the conversation, so its hooks tell it
// from a child process that inherited the window's environment. A task's run
// names none, and keeps to the conversation of its first prompt.

package session

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// ConversationFile names the main conversation in a run directory.
const ConversationFile = "conversation.json"

// Conversation is a window's main conversation: the one the operator talks
// to, whose prompts and state are the window's, and which a resume opens.
type Conversation struct {
	// Harness is the harness that holds it.
	Harness string `json:"harness"`
	// IDs are the harness's IDs of it, the current one last: clearing it
	// goes on under a new ID in the same window.
	IDs []string `json:"ids"`
	// Started is true once the harness has started it in the window: until
	// then the window may be held at a dialog that comes before it.
	Started bool `json:"started,omitempty"`
	// Clearing is true from the end of a cleared conversation to the start
	// of the one that follows it.
	Clearing bool `json:"clearing,omitempty"`
	// CompactionBegan and CompactionEnded are when its last compaction began
	// and completed. One that was cancelled, or refused, never completes.
	CompactionBegan time.Time `json:"compaction_began,omitzero"`
	CompactionEnded time.Time `json:"compaction_ended,omitzero"`
}

// Main is the current ID.
func (c Conversation) Main() string {
	if len(c.IDs) == 0 {
		return ""
	}
	return c.IDs[len(c.IDs)-1]
}

// Has reports whether id is, or was before a clear, the conversation's.
func (c Conversation) Has(id string) bool { return slices.Contains(c.IDs, id) }

// Compacting reports whether a compaction began and has not completed.
func (c Conversation) Compacting() bool {
	return !c.CompactionBegan.IsZero() && c.CompactionEnded.IsZero()
}

// Cleared records that the conversation id ended because the operator
// cleared it. Another conversation's end, such as a child process's, changes
// nothing.
func (c *Conversation) Cleared(id string) {
	if id == c.Main() {
		c.Clearing = true
	}
}

// Start records that the harness started the conversation id in the window.
func (c *Conversation) Start(id string) {
	if id == c.Main() {
		c.Started = true
	}
}

// Follow makes id, a conversation that a clear started, the main one when
// the main one has just been cleared. A child process never clears the main
// conversation, so its own never follows.
func (c *Conversation) Follow(id string) {
	if !c.Clearing || id == "" || id == c.Main() {
		return
	}
	c.IDs, c.Clearing, c.Started = append(c.IDs, id), false, true
	c.CompactionBegan, c.CompactionEnded = time.Time{}, time.Time{}
}

// Compacted records a compaction of the conversation id beginning at at, or
// ending then.
func (c *Conversation) Compacted(id string, at time.Time, ended bool) {
	switch {
	case id != c.Main():
	case ended:
		c.CompactionEnded = at.UTC()
	default:
		c.CompactionBegan, c.CompactionEnded = at.UTC(), time.Time{}
	}
}

// ReadConversation reads the main conversation the run in dir names, and
// false for a run that names none, such as a task's.
func ReadConversation(dir string) (Conversation, bool, error) {
	var c Conversation
	data, err := os.ReadFile(filepath.Join(dir, ConversationFile))
	if errors.Is(err, os.ErrNotExist) {
		return c, false, nil
	}
	if err == nil {
		err = json.Unmarshal(data, &c)
	}
	if err == nil && c.Main() == "" {
		err = errors.New("it names no conversation")
	}
	if err != nil {
		return Conversation{}, false, fmt.Errorf("read %s in %s: %w", ConversationFile, dir, err)
	}
	return c, true, nil
}

// OpenConversation records that a window opens on the conversation id of
// harness, in the run directory dir. IDs it had before stay, and a clear or a
// compaction its last window left unfinished is over.
func OpenConversation(dir, harness, id string) error {
	unlock, err := lockConversation(dir)
	if err != nil {
		return err
	}
	defer unlock()
	c, _, err := ReadConversation(dir)
	if err != nil {
		return err
	}
	ids := slices.DeleteFunc(c.IDs, func(had string) bool { return had == id })
	return writeConversation(dir, Conversation{Harness: harness, IDs: append(ids, id)})
}

// UpdateConversation applies change to the main conversation the run in dir
// names. A run that names none is left alone.
func UpdateConversation(dir string, change func(*Conversation)) error {
	if _, ok, err := ReadConversation(dir); !ok {
		return err
	}
	unlock, err := lockConversation(dir)
	if err != nil {
		return err
	}
	defer unlock()
	c, ok, err := ReadConversation(dir)
	if !ok {
		return err
	}
	change(&c)
	return writeConversation(dir, c)
}

// ForeignConversation reports whether the run in dir names a main
// conversation and id is not it: a child process's, or one the operator has
// cleared. A run whose conversation cannot be read takes no event.
func ForeignConversation(dir, id string) bool {
	c, ok, err := ReadConversation(dir)
	return err != nil || ok && id != c.Main()
}

func lockConversation(dir string) (func(), error) {
	return lock(filepath.Join(dir, ConversationFile+".lock"))
}

func writeConversation(dir string, c Conversation) error {
	data, err := json.Marshal(c)
	if err != nil {
		return err
	}
	_, err = replaceFile(filepath.Join(dir, ConversationFile), data, 0o600, func() bool { return true })
	return err
}
