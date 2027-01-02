# Rounds

> **Owns:** when a round of an initiative is due, how engine starts one, the new conversation it starts in, `session restart`, a round's messages. **Not here:** how the session prepares one (`plugins/engine/skills/engine/references/rounds.md`) or curates (`plugins/engine/skills/engine/references/curation.md`), keeping the session open (`initiative-sessions.md`), approval in the session (there too).

A round is the session preparing what the operator decides next.

## Due

`planEnded` is the one function that says a plan ended, and whatever ends one
must call it. Only a plan that was approved counts. Several ends before the round
is ready make one round, and a round nobody started is called off when its plans
are open again. Its kind is `next`, or `review` when the initiative already had
ended plans and never a round, or the operator asked (`engine initiative round
<name> --review`). The session can only propose one.

## Starting it

The loop takes one step a pass, by `reconcile.DecideRound`, and only in an idle
session:

| The session | What happens |
| --- | --- |
| is idle | it saves, is cleared, and starts the round from the brief |
| works | engine waits until it is idle |
| heard from the operator within `RoundQuiet` | nothing is cleared: it is told that a round is due |
| has not saved after `RoundSaves` | nothing is cleared, and the pointer says so |
| lost its window | engine opens it again (`initiative-sessions.md`) |
| is closed, or was never opened | engine opens one, which starts the round from the brief |
| was given up after its conversations kept ending | the round stays due until the operator opens one |

The steps of the first row:

1. Ask it to save, and wait for `engine initiative saved`. When the operator typed
   in the session since (`Round.Spoken`), ask again, however long ago that was.
2. Clear the conversation with the harness's own command, until the host reports
   another one or `RoundCompacts` has passed. The window, attempt, credential and
   the address in the harness's apps stay. It is done only on what holds at that
   moment: not once the operator spoke, nor while a turn goes on. A harness that
   cannot clear compacts instead.
3. Move the initiative's own worktree, never a copy's directory, to the default
   branch.
4. Type the pointer to the round, which tells it to load the initiative
   (`initiative-documents.md`).

If engine was upgraded since the window opened, the window is restarted on the
same conversation before step 2, for the current skill. If the host was changed,
a new conversation opens there instead.

A step is recorded once it is done and typed under a key, so a restart of the
server repeats none. A step that fails holds the round up for a time only, and
the pointer says what was left out; text the operator has not sent holds it up
until it is gone. Comments wait until the pointer is typed. A window that opens
again while the session prepares gets the pointer again.

## A round without a session

`Sessions.openForRounds` opens one for a due round, on the host a new
conversation takes, also where the operator had closed the last. One they close
while the round is due stays closed for that round (`Round.Closed`), until
another plan ends or they ask for a re-evaluation. A closed initiative opens
none, and a round that is called off closes the session it had asked for, unless
its window is there already.

## Between rounds

`engine initiative session restart` is the operator's, and goes through the same
steps (`KeptSession.Restart`, a round of the kind `RoundOfRestart`), with these
differences:

- The operator may be there, since they wait for it.
- A session that never saves keeps its conversation, and they are told.
- The new conversation is told to load the initiative, and of no round. A round it
  was preparing is pointed to again.

It is refused while a round is starting, which does all of this by itself.

## Ready

`engine initiative ready` is refused while an ended plan lacks a result or a
lesson, or when the adapter does not accept the document's address: the server
gets that check injected (`CheckDocument`), since `internal/control` names no
harness. With `--quiet` a next step invites no one, for when an approved plan
that is next goes on.

## Curation

In a round the session also brings findings and documents up to date
(`initiative-curation.md`). That is its judgement: no step waits for it, `ready`
does not check it, and it sends the operator nothing but the round's own
invitation. Progress is in the state file the session keeps on the initiative,
so a window that opens again in the middle carries on from there. A save, close
or mark it repeats is refused and changes nothing.

## Its messages

They are the invitation, a prompt that has waited in the window while the session
prepares, and a round not ready after `RoundLate`. Each goes to Telegram once,
each initiative's on its own, and quiet hours apply. By default a late round
is sent only when it has no session (`notifications.md`). They are neither questions
nor notices: no count, stuck list, inbox or unattended decision holds them. A
link that Telegram refuses as a button is sent as text. The invitation is over
once the operator types in the session or the next round starts.
