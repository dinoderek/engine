# Kept sessions

> **Owns:** the session engine keeps open for an initiative: the server's record and loop, and on its host its window, conversation, worktree and copies, the five `session-*` host ops, and its rounds, their messages and approval in the session, and its quiet hold of a host. **Not here:** what the session may do on the server (`initiatives.md`), the adapter contract (`harnesses.md`), the operator's typed text and its signing (`pane-input.md`), a task's session (`session-start.md`).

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
- **Host unreachable, paused, held by an upgrade or for another's quiet hold, or
  at a usage limit:** wait. A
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
session moves when the operator runs `session open` or at the next round, once
it has saved, and as a new conversation. A copy never moves.

`session attach` finds the calling session's conversation and its directory
through the adapter, not from the shell. It replaces the session there is.

**Comments** are the operator's messages on the initiative (`initiative say`,
`engine tell`). Once the session is idle the loop types a line that says how to
read them, never their text.

## Rounds

A round is the session preparing what the operator decides next. How it does so
is in `plugins/engine/skills/engine/references/rounds.md`.

**Due.** `planEnded` is the one function that says a plan ended, and whatever
ends one must call it. Only a plan that was approved counts. Several ends before
the round is ready make one round, and a round nobody started is called off when
its plans are open again. Its kind is `next`, or `review` when the initiative
already had ended plans and never a round, or the operator asked (`engine
initiative round <name> --review`). The session can only propose one.

**Starting it.** The loop takes one step a pass, by `reconcile.DecideRound`, and
only in an idle session:

1. The operator typed within `RoundQuiet`: type the pointer, and nothing else.
2. Ask it to save, and wait for `engine initiative saved`. Without that within
   `RoundSaves` nothing is compacted, so that nothing is lost.
3. Compact, until the host reports the end or `RoundCompacts` has passed. If
   engine was upgraded since the window opened, restart the window on the same
   conversation instead, for the current skill; if the host was changed, open a
   new conversation there.
4. Move the initiative's own worktree, never a copy's directory, to the default
   branch.
5. Type the pointer to the round.

A step is recorded once it is done and typed under a key, so a restart repeats
none. A save, a compaction or a move that fails holds the round up for a time
only, and the pointer says what was left out; text the operator has not sent
holds it up until it is gone. Comments wait until the pointer is typed. A window
that opens again while the session prepares gets the pointer again.

**Ready.** `engine initiative ready` is refused while an ended plan lacks a
result or a lesson, or when the adapter does not accept the document's address:
the server gets that check injected (`CheckDocument`), since `internal/control`
names no harness. With `--quiet` a next step invites no one, for when an approved
plan that is next goes on.

**Its messages** are the invitation, a prompt that has waited in the window while
the session prepares, and a round not ready after `RoundLate`. Each goes to
Telegram once, each initiative's on its own, and quiet hours apply. They are
neither questions nor notices: no count, stuck list, inbox or unattended decision
holds them. A link that Telegram refuses as a button is sent as text. The
invitation is over once the operator types in the session or the next round
starts.

## Approval in the session

`engine plan approve <plan> --quote "<words>"` from the session approves and
starts a plan of its initiative. The words must be in one message that was typed
in this very session, that the server verified (`pane-input.md`), and that is
later than the last change of the plan and of each card: the server received it
later, and the operator entered it later by the host's clock, with no allowance
for one that runs behind, unlike `engine answered`. A message whose time of entry
the hook could not tell, or that was submitted later than the server received
it, as by a clock that runs ahead, approves nothing. A lead shorter than the
post took cannot be seen.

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
