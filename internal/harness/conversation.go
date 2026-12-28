package harness

// Conversation is a conversation engine names, for a session engine keeps
// open: one the harness starts under ID, resumes by it, or starts under it
// as a copy of From, which stays as it is.
type Conversation struct {
	ID string
	// Resume opens the conversation ID as it was left.
	Resume bool
	// From is the conversation a new one copies.
	From string
}

// Conversations is what an adapter knows of the conversations its harness
// holds under a name. The harness finds a conversation by its ID in the
// directory it was started in.
type Conversations interface {
	// CheckID refuses an ID the harness would not take for a conversation.
	CheckID(id string) error
	// Compacting reports whether screen, the visible pane with its escape
	// sequences, shows the conversation being compacted. The conversation's
	// own text does not count.
	Compacting(screen string) bool
	// Compact is the line that, typed in the session, has the harness compact
	// the conversation.
	Compact() string
	// Clear is the line that, typed in the session, ends the conversation and
	// starts an empty one in the same window, or "" when the harness has none.
	// The hook events of both say so (Event.Cleared), under their own IDs.
	Clear() string
	// CheckDocument refuses an address that is no page of the apps where the
	// harness's sessions keep the documents they write for the operator.
	CheckDocument(address string) error
	// Calling is the conversation of the session whose shell runs this
	// process, or "" outside one.
	Calling() string
	// Dir is the directory the conversation id was started in, as its record
	// on this host says, or an error when this host has none.
	Dir(id string) (string, error)
}
