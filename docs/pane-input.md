# Pane input

> **Owns:** how what the operator types into a session's pane reaches the server: the typed-text log, the prompt hook, its run files and how a fake shows. **Not here:** the `pane-input` op and what it resolves (`operator-inbox.md`), the adapter contract (`harnesses.md`), the host ops (`coordinator.md`).

## Why

A question holds its task in `needs-human`. What the operator types into the
session's pane reaches only the session, so a pick would leave the task
held, and the session could not prove what they said. The prompt hook, `engine hook prompt --harness <name>`
on every submitted prompt, closes that gap with no command for the
operator.

## Telling the operator's prompts from engine's

Before engine sends text to a run's session, it logs its SHA-256,
trimmed of surrounding white space, in the run's `typed.jsonl`: the spawn
logs the kickoff before the window opens, the coordinator each wake, and
what a resume submits (`continue`, or text left unsent), through the host's
`typed` op. Text it cannot log it does not type; a spawn that cannot log
its kickoff fails. An older host's refusal of the op lets the text through:
it has no prompt hook either.

In a server run only, the hook logs every submitted prompt in `prompts.jsonl`,
by hash. Each logged hash accounts for one
prompt, so text the operator retypes later is still theirs.
A prompt from another session than the run's first is ignored: a reviewer
the session started, or, except in a kept session
(`initiative-sessions.md`), Claude Code's after `/clear`.
A prompt the transcript holds only as a turn the harness injected, such
as a subagent's report, is dropped unposted.

## Posting

The operator's prompt is queued in `pane-<n>.json` for a background
`engine hook prompt --harness <name> <run-dir> <n>`, since a harness may
write a prompt to its transcript only after its hooks run. It waits up to a
minute for the adapter's `Prompts` to hold the text exactly, then posts it
verbatim with the `pane-input` op, on the run's credential, saying whether
it was found and when it was submitted; in a kept session, also when it was
entered, which may be a turn earlier. The queue file keeps what it
vouches, so every retry is the same request under the same key.

An unanswering or failing server is retried for 15 minutes. An unposted prompt stays queued for the
session's next prompt to post again; a post locks its queue file, so two
never race. Posted, refused or unpostable, it is dequeued. `pane.jsonl` logs each
outcome: its update IDs or its error. If the background start fails, the
hook posts at once, once.

## Detection, not prevention

A server run's spawn writes an Ed25519 seed to the owner-only `pane-key`
and returns its public half, which the coordinator stores on the attempt.
The hook signs the attempt, request key, time, transcript claim and text
with it. A post unsigned, failing the attempt's key, or missing from the
transcript is still recorded, and still picks a choice, but the server
raises one coordinator note and lets nothing quote it. A
session that runs the hook or reads its run directory can avoid the note, so
pane text, however well vouched, approves at most a plan of the session's
initiative (`initiative-sessions.md`), never a merge (`operator-inbox.md`).
`collect` never lists `pane-key`.

## When each side last spoke

The attempt keeps `operator_spoke`, when the operator last typed in the pane,
harness commands aside, and `session_spoke`, the idle session's last activity
(`session-signals.md`), both by the host's clock. With no
transcript, that activity is the pane log's, which a redraw advances.
