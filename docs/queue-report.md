# Queue report

> **Owns:** the fleet queue: what the `fleet-queue` read and `engine queue` show, where each part comes from, how it is dated and what may not be claimed. **Not here:** past slot use and the status and progress reports (`reports.md`), the merge order (`merge-queue.md`), turns (`plan-finalisation.md`), slots and parking (`hosts-and-sessions.md`).

One operator-only read, `FleetQueue` in `internal/control/fleetqueue.go`, says
what holds each host's slots and what waits for them. A new surface renders
it and adds no rule. `internal/queueview` writes the text of both
the command and Telegram. The read asks no host or GitHub, writes
nothing and decides nothing.

## Three sources, never mixed

| Source | Gives | Fresh as of |
| --- | --- | --- |
| Records | work, turns, queues, pauses, causes | the read, in one transaction |
| The last pass (`StatusPass`) | capacity, local gates, what each host said to a waiting task, host faults | `pass.read`, or a host's own `read` |
| Merge calls out (`Service.BeginMerge`) | which host is on a merge, and since when | the read; lost with the server |

- **State before numbers.** A host is `fresh`, `stale` (over `PassFresh`),
  `unreachable` or `unread`. Any state but `fresh` marks capacity as old
  evidence. A host that stops answering keeps its last capacity and time, in
  memory. With none, capacity is missing, never zero.
- **Empty is known.** Every list is present and empty when there is nothing.
  `idle` is nothing to coordinate, now or in the last pass: no host is read.
- **Bounded.** A list holds at most `queueRows` rows after the host filter;
  `more` counts the rest.

## Capacity

`capacityOf` in `internal/controlrun` splits charged slots into running,
reserved and lent, which never overlap. Reserved is for a wake not yet sent or
a start the pass just made. Parked sessions hold no slot and are counted
apart. Where a host's session records cannot be read, `unsplit` is set:
`running` counts every slot known to be busy, and any count may leave sessions
out. A harness's count leaves out unreachable hosts.

## Work

- **An unplaced task of a running plan appears once,** as ready or as blocked, whether or
  not it is still in a queue. What is stuck
  (`reports.md`) goes on its row, or its session's; `operator` marks what only
  the operator ends, and one `alert` spans every row it frees.
  A plan that waits to run after another is one blocked row. Stopped plans'
  unplaced work is not listed, as nothing is to start it.
- **Ready** tasks keep placement's order and each host's reason while they are
  as the last pass saw them. A task changed since has `assessed` false, not an
  old answer. One that the pass kept from placement (`HeldBack`), such as for
  recovery or an old window, is blocked. `compatible` tells a full host from an unfit one.
- **A turn's clock:** `remaining_seconds` is live for a holder, frozen while
  `paused`, and what a returning task still has while it waits.

## Merges and integrations

They are separate lists, as an integration lands on a plan's branch.

No state says "merging". A call covers the host's checks before the merge, and
the host reports nothing until it ends, so `calling` reads "merge call in
progress". A call whose entry was withdrawn or replaced is a `detached` row:
it can still land. An integration's call is a record that outlives the server,
so its outcome may be unknown rather than pending. `unsettled` marks an entry
whose earlier call has no known outcome; a first call out never sets it. A
final request's refresh ends with its turn, so it shows the turn's deadline.

## Tests and checks

A session's `tests` are local gates its runners reported (`test-stages.md`),
its `checks` GitHub's at one head. Never mix them, nor fill either from a step
or past gate run. A host's and the fleet's `tests` say who reports any: a
session showing none may still test. `observed_since` is when engine first saw
checks run, not their start.

## The command

`engine queue [--host <host>] [--json] [--watch]` groups rows by host, then
repository. `--host` keeps rows that name no host, and refuses a host that
neither `hosts.toml` nor any work names, once hosts have been read. `--watch`
reads every 10 seconds; with `--json` each snapshot is one line. An interrupt
exits 0. A server that stops answering is reported once on stderr and asked
again; a refusal exits 1.
