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
	// Address is the last address, in output, the raw bytes of a window's
	// log, at which the operator opens the conversation in the harness's
	// apps, or "" when output holds none. Only what the harness itself draws
	// counts, never an address in the conversation's text.
	Address(output []byte) string
	// Compacting reports whether screen, the visible pane with its escape
	// sequences, shows the conversation being compacted.
	Compacting(screen string) bool
}
