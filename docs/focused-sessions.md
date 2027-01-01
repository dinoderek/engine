# Focused sessions

> **Owns:** assignments: the work one session delegates to another, its record, `engine session`, how questions, waits and results travel, who may act and what is logged. **Not here:** the access of sessions in general and the log's other lines (`control-server.md`), an initiative's own session (`initiative-sessions.md`).

An assignment gives research or planning a durable identity that is no plan,
window or attempt. No pass starts one, and `engine serve` leaves
`Service.Delegation` off: to a client each `assignment-*` op is an unknown
operation.

## Commands

`engine session --help` has the usage. A spawn returns the ID at once. Without
`--initiative` the work goes to the caller's open initiative; `none` is none.
`show` is the bounded context (`assignment_context.go`) that a new conversation
starts from: no transcript, nothing typed in a pane, each long text cut and named.
`show --full` is the whole record. Lists and `updates`, of an assignment or of
everything, come in pages; `record_next` is where the next starts.

Keep evidence of standalone work with `engine session file`, which stores and
checks versions as an initiative's files do (`initiative-documents.md`). Work in
an initiative shares its brief, findings and files. Files are closed to changes
once the assignment completed or stopped.

## Results, questions and waits

- **A result is saved with its pointer.** One transaction ends the assignment
  and puts an `assignment-notice` on the requester's thread
  (`assignment_return.go`), which names the assignment and never quotes the
  result. Its `to` tells a planning conversation from the planner of the same
  plan. An end's is outdated once the assignment is past its `version`.
- **No requester left** (its work or assignment ended, the operator closed its
  conversation, or its plan has its tasks and the planner ended; a failed
  assignment can be retried, so it is still there): the pointer goes, marked
  `told`, on the open work and initiative it was for. The result is always on
  the assignment. A decision or an answer that the operator changes after the
  end is pointed to in the same way.
- **The operator gets a message** only of an end they asked for, directly or in
  a request that a session passed on with `--quote`. The server finds those
  words in a message of theirs to that session, and keeps its number (`asked`),
  not the words. It is attribution, never consent.
- **A question goes to the requester** as an `assignment-question`
  (`assignment_ask.go`): no hold, no inbox, no default answer. Any other
  session's reply answers it, as that session's word. Of several, `show` has the
  one that holds: the operator's, else the latest. With a class, `--operator` or
  no requester left, it is the operator's ordinary question
  (`operator-inbox.md`), which no session answers and no unattended setting
  settles. Its notice quotes its start and is outdated by the answer alone,
  never by `version`. If the requester ends first, the question stays open,
  `show` says so (`requester_gone`), and the session can ask the operator.
- **A wait** records what it is for: children and its own questions, so two
  never wait for each other. If one of them needs no wait (ended, answered,
  asking, or with no requester left to answer), the reply names it (`settled`)
  and no wait begins. Nothing wakes a session yet; `resume` ends a wait.
- **A stop** is of one assignment. `--tree` takes all below it in the same
  transaction, also under one that has ended. A failed one stops too, so that no
  retry brings it back.
- A session cannot delegate the objective that it, or one above it, has.

## Storage

The record is `Assignment` (`internal/control/assignment.go`), ID `s<n>`, in the
table `assignments`, with the work it is for in `assignment_work`
(`assignment_tx.go`). Both are additive: an older database gets them on open.

- **Never an item.** Approval, rounds, PRs and item lists do not see one. Checks
  that need an item's repository read a stand-in, `Tx.subject`. A new query over
  attempts of any kind must carry `workAttempt`, which leaves theirs out.
- **Role and collaboration are separate.** `role` is research or planning;
  `collaborative` says that the operator takes part.
- **Identity is derived.** The server sets the repository, the requester, the
  parent and the root from the caller's credential. A request that names another
  repository is refused. The requester is logical: an item and a kind, so a later
  attempt is the same one, and a planning conversation is not the planner of its
  plan.
- **Attempts** are ordinary rows of `attempts` whose item is the assignment's ID.
  One ends only with its assignment's state, never by itself.
- **History** is an update of the op's own kind on the assignment, for each
  change: `updates` reads it.

States: `queued`, `running`, `waiting` with a reason, then `completed`, `failed`
or `stopped`. Only a failed one is queued again, by a retry, with its checkpoint
kept. Every change but a stop needs the current version, so of two made from one only
the first is kept.

## Replays

A spawn's key belongs to its requester for good. The same key and content find
the same assignment, from a later attempt and after its receipt expired; other
content is a 409. The reply is then the assignment as it stands. An end
(finish, fail or a session's own stop) revokes the credential but for its exact
retry (`selfEnding`). The end of the requester, or of a parent, changes no
assignment.

## Access

| Who | May |
| --- | --- |
| any session of the repository, the operator | spawn, stop, retry, get, show, list, tell, reply, files |
| the assignment's current attempt | checkpoint, wait, resume, finish, fail, ask |
| the coordinator | claim, which starts an attempt; fail |

An assignment's session also has the ordinary work of its repository
(`sharedWork`), and can delegate again. It is in no initiative's group, whichever
it was placed in: a requester chooses that, and it would open what the operator
typed in the initiative's conversation. What they type in an assignment's is its
own session's alone.

## Audit

Every session request that changes an assignment gets a `session-access` line,
within its own group too, whatever its result. The line of an assignment's
session has its `assignment` and `parent`, and `role` is then the assignment's.
Only that assignment is its own work (`same`). Work in the initiative it was
placed in is `plan`, any other `initiative` or `ungrouped`, its requester's task
too.
A target that is an assignment has its `parent`; work a spawn names is a target
`for`. Lines hold identifiers and outcomes, never an objective, a checkpoint, a
result, a reason or a key. To follow one assignment:

```sh
sed -n 's/^.*session-access //p' ~/.local/share/engine/server/serve.log |
  jq -c 'select(.assignment=="s7" or any(.targets[]?; .id=="s7"))'
```
