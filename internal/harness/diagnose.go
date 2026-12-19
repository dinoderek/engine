package harness

// Diagnoser is an adapter that runs a diagnosis: one short-lived,
// non-interactive harness process that reads a prompt and evidence and
// answers in a given JSON shape. The core runs it in an empty scratch
// directory, on a scrubbed environment, with no window, and kills it and its
// children at its timeout. An adapter without it runs no diagnosis.
//
// The command must run on the host's usual sign-in through the pinned
// binary: never a named API key, never a fallback model or provider. It must
// load none of the user's or a project's customizations that act (hooks,
// plugins, MCP servers) and keep no session to resume. No tool it offers may
// run a command, and none may write a file: one that could is turned off,
// or a read-only sandbox denies the write.
type Diagnoser interface {
	// DiagnosisCommand is the command line, after the binary, of the
	// diagnosis d asks for.
	DiagnosisCommand(d Diagnosis) DiagnosisCommand
	// DiagnosisAnswer reads the process's standard output: the answer and
	// the usage, when the harness reports it. An output with no answer, or
	// one the harness marks as an error, is an error, and holds no output.
	DiagnosisAnswer(stdout []byte) (Answer, error)
	// DiagnosisSignedOut reports whether the harness binary bin says that
	// the sign-in a diagnosis runs on is signed out. What it cannot read
	// is not signed out.
	DiagnosisSignedOut(bin string) bool
}

// Diagnosis is what one diagnosis asks.
type Diagnosis struct {
	// Prompt is the instruction; the evidence reaches the process on its
	// standard input.
	Prompt string
	// Schema is the JSON Schema the answer must meet, and SchemaFile a file
	// holding it, outside Dir.
	Schema     string
	SchemaFile string
	// Model and Effort are what the process runs at.
	Model, Effort string
	// Dir is the empty scratch directory the process runs in.
	Dir string
}

// DiagnosisCommand is how the core runs a diagnosis.
type DiagnosisCommand struct {
	// Args follow the binary.
	Args []string
	// Env are variables set for the process, on top of the core's scrubbed
	// environment: where the harness keeps its sign-in, never a credential.
	Env map[string]string
}

// Answer is what a diagnosis answered.
type Answer struct {
	// Text is the answer as the harness gave it, unchecked against the
	// schema.
	Text string
	// Usage is nil when the harness reports none.
	Usage *Usage
}

// Usage is what one diagnosis consumed, as the harness reports it.
type Usage struct {
	// InputTokens counts every input token, CachedInputTokens those read
	// from a cache among them.
	InputTokens       int64 `json:"input_tokens"`
	CachedInputTokens int64 `json:"cached_input_tokens,omitempty"`
	OutputTokens      int64 `json:"output_tokens"`
	// CostUSD is the harness's own estimate, nil when it gives none. A
	// subscription sign-in is not billed by it.
	CostUSD *float64 `json:"cost_usd,omitempty"`
}
