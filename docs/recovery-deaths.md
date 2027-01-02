# Recovered deaths

> **Owns:** what the death class observes and does. **Not here:** the other classes and recovery's restart, move and hold (`recovery-classes.md`), the policy, incidents, budgets and loop (`recovery-policy.md`), how a death is recorded and counted (`session-signals.md`).

The death class (`internal/controlrun/death_recovery.go`) handles a
claimed crash before the cap, an early death, an out-of-memory or upgrade
death and a planner's first early death, once legacy has recorded it: one
incident per attempt, or per host and loss. The incident holds the item's
next dispatch, its slot left to others, until a decision releases it:
`resume` as legacy places it (for a loss, every item lost there, never one
alone), `restart` on the dead session's host and harness, `move` to
another host, after an out-of-memory kill the one with the most available
memory. `wait` backs off. A recovery `hold` settles the incident and leaves
the task waiting for a resume (`permissions.md`). A death in a host event the host class
handles is left to legacy, under the host's pause, unless it still waits
once that incident escalates or closes. Advise releases the dispatch once
a round ends and never pins placement. Released, the incident holds
nothing and starts no round. The death's notice says recovery chooses, or
in advise that it waits for its advice; an upgrade death keeps its
engine-bug notice. A release is verified when a newer execution claims the
work, on the dead host for a restart and off it for a move; a loss's
resume when nothing lost there still waits. It fails if that execution
ends unclaimed, once the host class handles the dead host, or still
waiting for a slot at its next check. Crashes in a row, the cap, a second
early death and a planner's stop count as in legacy across replacements,
and are never diagnosed.
