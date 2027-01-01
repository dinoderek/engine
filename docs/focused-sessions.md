# Focused sessions

> **Owns:** assignments: the work one session delegates to another, its record, who may act on it and what is logged. **Not here:** the access of sessions in general and the log's other lines (`control-server.md`), an initiative's own session (`initiative-sessions.md`).

An assignment gives research or planning a durable identity that is no plan,
window or attempt. No pass starts one, and `engine serve` leaves
`Service.Delegation` off: to a client each `assignment-*` op is an unknown
operation.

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
kept. Every change but a stop needs the current version.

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
| any session of the repository, the operator | spawn, stop, retry, get, list |
| the assignment's current attempt | checkpoint, wait, resume, finish, fail |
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
