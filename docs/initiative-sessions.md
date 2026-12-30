# Kept sessions

> **Owns:** the session engine keeps open for an initiative: the server's record and loop, and on its host its window, conversation, worktree and copies, the five `session-*` host ops, approval in the session, and its quiet hold of a host; and the troubleshooting sessions that share those ops. **Not here:** its rounds and `session restart` (`initiative-rounds.md`), what the session may do on the server (`initiatives.md`), the adapter contract (`harnesses.md`), the operator's typed text and its signing (`pane-input.md`), a task's session (`session-start.md`).

A kept session is a window on a conversation engine names, so a later window
resumes it after a death, a reboot or an upgrade. The operator talks to it:
it is attended, and the merge guard still applies.

## Planning sessions

The operator or an initiative session runs `engine plan session open <idea>`
for an idea or unapproved draft. Each plan can have one open. Engine posts
the app link on the initiative when the host reports it and when it changes.
`engine initiative show` lists these windows under Planning.

The key in `initiative_sessions` is the initiative ID for its main session,
the plan ID for a planning session. Both own attempts on the initiative.
Only the main session uses the item’s attempt pointer, receives comment
pointers and handles rounds and restarts. Each planning record holds its
own current attempt, clear boundary and worktree name. Quiet holds belong
to the individual session across resumes and conversation loss. Only the
session that stopped a plan can undo that stop on its own. A stop without a
planning ID belongs to the main session. Task and planner credentials see
neither the kept windows nor their operator notices.

After approval the session can still save findings, documents and the brief.
`engine plan session close` ends the calling planning session. From outside,
name the plan. Closing keeps the draft. Ending, deleting or unlinking the
plan or closing or deleting the initiative ends the session with the same
worktree checks. An approval alone leaves it open to finish saving.

## Keeping it open

The session is an attempt on the initiative, so it has a credential, hooks and
signed input like any other. No coordinator pass, recovery class, stall, stuck
or host-loss rule, cleanup or slot count sees it (`workAttempt`): what lists
attempts must leave an initiative's out.

`controlrun.Sessions` keeps it instead, every 30 seconds and after a command
that concerns it, whether or not a plan runs. `reconcile.DecideKept` decides from
the record (`control.KeptSession`) and the host's `session-read`. It calls no
model. What it cannot read means wait, since a second window on a conversation
is worse than none.

- **Alive:** nothing, however long it is idle.
- **Host unreachable, paused, held by an upgrade or for another's quiet hold, or
  at a usage limit:** wait. A
  host whose engine has no session ops is told once.
- **Window gone:** resume, in the same attempt.
- **Two resumes in a row whose windows end within `KeptShort`, a copy's directory gone, or
  a host that forgot it:** a new conversation from the brief, in a new attempt,
  with one notice. If that one is lost before it held, nothing opens, not even
  for a due round, until the operator runs `session open`.

An opening is recorded before the host is asked, and asked for again under its
key until it answers. An attempt that ends leaves its window on a list (`Left`),
which is closed before anything else opens on that host.

## The operator's commands

`engine initiative session open|close|attach|restart|show`, and `engine attach
<initiative>`. A close ends the attempt and removes the worktree when it is
clean; else it is kept and reported. The next open starts from the brief.

A new conversation starts on the initiative's host (`initiative edit --host`),
else the default one (`initiative settings host`), else the server's own. An open
session moves when the operator runs `session open` or at the next round, once
it has saved, and as a new conversation. A copy never moves.

`session attach` finds the calling session's conversation and its directory
through the adapter, not from the shell. It replaces the session there is.

**Comments** are messages on the initiative (`initiative say`, `engine tell`) by
the operator or a session of one of its plans. Once the session is idle the loop
types a line that says which of them wrote and how to read it, never the text.

## Approval in the session

`engine plan approve <plan> --quote "<words>"` from the session approves and
starts a plan of its initiative. The words must be in one message that was typed
in this very session, that the server verified (`pane-input.md`), and that is
later than the last change of the plan and of each card: the server received it
later, and the operator entered it later by the host's clock, with no allowance
for one that runs behind, unlike `engine answered`. A message whose time of entry
the hook could not tell, or that was submitted later than the server received
it, as by a clock that runs ahead, approves nothing. A lead shorter than the
post took cannot be seen. Once the loop has seen that the conversation was
cleared, by engine or the operator, words from before approve nothing either
(`KeptSession.Cleared`): the new one cannot tell what they were about.

Any update on the plan or a card counts as a change unless its kind is in
`unchanging`, so a new kind is one until listed; a new way to change a card must
leave an update on its plan. The approval is the operator's. It keeps the quote
and its message, in the plan's thread and for a week in `engine summary`, so that
they can check it. It never approves a merge.

## Holding a host quiet

`engine host quiet` (`internal/control/quiethold.go`) lets the operator or an
initiative's session keep new sessions off a host while it measures. A plan's
task sessions have no right to it.

- **One holder a host,** and a session ends only its own hold. The operator ends
  any, also with `engine host resume`.
- **It ends by itself,** at most `QuietLimit` after it began. A repeat by its
  holder moves the end within that, and tells no one; a session's new hold tells
  the operator once.
- **It ends early when the session is closed for good:** by the operator, or with
  its initiative. A resume, or a new conversation in place of a lost one, keeps
  it. Whatever closes a session for good must call `closeKept`.
- **Its holder's own session may resume there,** to go on and to end it.
- **The reply lists the sessions still running there** by name, state and start,
  and nothing else of them. Other initiatives' are apart, in `kept`: they never
  end, so a holder waits until none of them works.

## Troubleshooting sessions

A helper (`control.Assist`) is an attended session beside one thing that needs
the operator (`Intervention`: an alert, a question, or a host recovery gave up
on). The operator's `assist-start` op opens one, `assist-close` ends it, and
`assists` lists both. The same loop runs it through the same ops, on a separate
record, and never resumes, types to or replaces it.

- **Isolated:** its own window, worktree and conversation, named `assist-<id>`.
  It is no attempt, and its credential is one the server does not know: engine
  commands there are refused, and never fall back to the operator's.
- **One for each generation,** which tells a problem from its return.
  When the problem ends, what is not open stops; an open one stays.
- **Placed** on the affected host if it can take it, else the freest. It never
  probes a usage limit, and holds a slot until idle for `AssistPark`. Neither it
  nor a dispatch takes a slot taken since its fleet was read.
- **An unanswered launch** is asked for again in the same words for `AssistTry`.
  Its host is given up, or the end recorded, `AssistSettle` later: a late window
  would be nobody's.
- **Closed** by the operator, when its window ends, or after `AssistIdleLimit`
  idle and clean. A worktree with work in it is kept, and the operator told.
  Off `hosts.toml`, a close checks nothing.
- **Its kickoff** is clipped, redacted facts marked as data. It fits a tmux
  command: keep the bounds in `assist_kickoff.go`.

## No run

It has no `run.json`, so nothing that counts, releases, archives or recovers
runs sees it. Its record is `<name>.json` in
`~/.local/share/engine/kept-sessions/`, beside a run directory for each
attempt, which the window exports as `ENGINE_RUN_DIR` for the hooks. Its
window and worktree are `<name>.session`; a task's name ends in its number.
The window lets the host sleep, since it may stay idle for ever.

## The ops

Each takes one JSON object on standard input (`internal/hostops/kept*.go`)
and refuses a field it does not know.

| Op | Does |
| --- | --- |
| `session-open` | starts, copies or resumes the conversation, on the `initiative` role |
| `session-read` | reports the window, state, address, conversation, compaction and worktree |
| `session-type` | types one line, or a harness command such as `/clear` |
| `session-move` | fetches, then moves the worktree to a commit |
| `session-close` | closes the window, and removes the worktree when asked |

`session-open` and `session-type` carry a request key: repeating one does
nothing more, even after its window has ended, and an opening closed, even
before it came, or followed by another is refused. A new opening needs a new key. Resuming
keeps the attempt; a new conversation needs a new one.

A window is known by its harness's pane and its tmux server's start time,
since a new server reuses IDs: the operator may rename, split or move it. A
close or a resume ends every pane of a window that kept its name.
`tmux_lost` says that server has ended.

The address comes from the harness's own record of the session, never from
the screen, where the conversation's text could forge one.

## The conversation

`conversation.json` in the run directory names the main one. The
`conversation` hook moves it only when the main conversation ends by a `/clear`,
the operator's or engine's, and another starts by it. A child process inherits the
window's environment, but its events carry its own ID, so its state, prompts
and usage limits are ignored. Conversations the operator opens in the window
another way, as with `/resume`, are not followed: the state then reads
unknown, and nothing is typed.

One conversation never has two live kept windows: openings on a host take
turns.

## Typing

Text is logged as engine's before it is typed. It is refused at a dialog,
while the input holds unsent text or the state is unknown, and during a
compaction. Real permission dialogs open in this window, so Enter is pressed
only once the input box at the foot of the screen shows the typed text; only a
dialog that opens in the instant between that look and the key still gets it.
A line a dialog overtakes is `unconfirmed`: it stays in the input for the
operator to send or clear, and is never typed again.

A compaction that is refused or cancelled tells no hook, so one
without an end counts as running only while the screen shows it. Then it is
reported as neither running nor completed.

## Directories

The worktree is detached, made with plain git and never provisioned. A move
or removal refuses files git does not ignore and commits origin lacks.

A copy runs in the original conversation's directory, where the harness finds
it. That directory is the operator's: engine never moves, removes, trusts or
untrusts it, and opens nothing when it is gone. Its first trust prompt, if
any, waits for the operator as a dialog. The copy may read the session's own
worktree, which engine does trust, without a prompt.
