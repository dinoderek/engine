# Kept sessions

> **Owns:** the session engine keeps open for an initiative: the server's record and loop, and on its host its window, conversation, worktree and copies, and the five `session-*` host ops. **Not here:** what the session may do on the server (`initiatives.md`), the adapter contract (`harnesses.md`), the operator's typed text and its signing (`pane-input.md`), a task's session (`session-start.md`).

A kept session is a window on a conversation engine names, so a later window
resumes it after a death, a reboot or an upgrade. The operator talks to it:
it is attended, and the merge guard still applies.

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
- **Host unreachable, paused, held by an upgrade, or at a usage limit:** wait. A
  host whose engine has no session ops is told once.
- **Window gone:** resume, in the same attempt.
- **Two resumes in a row whose windows end within `KeptShort`, a copy's directory gone, or
  a host that forgot it:** a new conversation from the brief, in a new attempt,
  with one notice. If that one is lost before it held, nothing opens until the
  operator runs `session open`.

An opening is recorded before the host is asked, and asked for again under its
key until it answers. An attempt that ends leaves its window on a list (`Left`),
which is closed before anything else opens on that host.

## The operator's commands

`engine initiative session open|close|attach|show`, and `engine attach
<initiative>`. A close ends the attempt and removes the worktree when it is
clean; else it is kept and reported. The next open starts from the brief.

A new conversation starts on the initiative's host (`initiative edit --host`),
else the default one (`initiative settings host`), else the server's own. An open
session moves only when the operator runs `session open`, and as a new
conversation. A copy never moves.

`session attach` finds the calling session's conversation and its directory
through the adapter, not from the shell. It replaces the session there is.

**Comments** are the operator's messages on the initiative (`initiative say`,
`engine tell`). Once the session is idle the loop types a line that says how to
read them, never their text.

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
| `session-type` | types one line, or a harness command such as `/compact` |
| `session-move` | fetches, then moves the worktree to a commit |
| `session-close` | closes the window, and removes the worktree when asked |

`session-open` and `session-type` carry a request key: repeating one does
nothing more, even after its window has ended, and an opening that was closed
or followed by another is refused. A new opening needs a new key. Resuming
keeps the attempt; a new conversation needs a new one.

A window is known by its harness's pane and its tmux server's start time,
since a new server reuses IDs: the operator may rename, split or move it. A
close or a resume ends every pane of a window that kept its name.
`tmux_lost` says that server has ended.

The address comes from the harness's own record of the session, never from
the screen, where the conversation's text could forge one.

## The conversation

`conversation.json` in the run directory names the main one. The
`conversation` hook moves it only when the main conversation ends by the
operator's `/clear` and another starts by it. A child process inherits the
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
