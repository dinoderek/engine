# Unattended mode

> **Owns:** settings, deadlines, the agent decider, decision history and corrections. **Not here:** question holds and chat (`operator-inbox.md`), merge checks (`merge-queue.md`), when Telegram sends them (`telegram.md`), the decider’s evidence and answer (`recovery-diagnosis.md`).

## Settings

Run `engine unattended <id>` to see the effective mode, wait and decider with each source. Defaults are off, 15 minutes and recommendation. A task inherits each missing part from its plan, then repository.

```sh
engine unattended r1 on --wait 30m
engine unattended p2 off
engine unattended t3 on --wait 0 --decider recommendation
engine unattended t3 inherit
```

Only the operator can change settings. The CLI reads the version before writing. On and off preserve unspecified local options. Inherit clears the local setting before applying any supplied options. Wait accepts nonnegative Go durations. Switching off preserves recorded decisions.

## Questions

Ask with a lower-case class, choices, a recommendation, evidence and `--undo` describing reversal. Mark physical intervention such as signing in or repairing a host with `--reserved hands`, and a red merge with `--reserved red-merge`. These marks and the data, security, permission, objectives and outward or costly classes require direct operator resolution. Unclassified and fleet questions also wait. A green tested-head offer can grant delegated approval under the same head and expiry rules as direct approval. For those checks load `merge-queue.md`.

The asking task's settings apply even when it asks on its plan. With zero wait, a recommendation returns a `decision` alongside the question without holding the task. Otherwise the server measures from the question. Chat restarts the wait from the latest message on either side, with a 15-minute minimum even if the setting changes to zero. The coordinator checks outstanding questions each pass, including after downtime. The server also checks before accepting answers and when settings change. An answer after expiry gets a conflict naming the winning update.

An operator's assistant can use `engine decide <question> "<answer>" --why "<reason>" --undo "<cost>"` with the operator credential. It records `operator-assistant` as author. Each reason and undo cost allows 4000 bytes. Neither this command, the agent nor a recommendation can settle reserved questions, or one the agent handed back.

## The agent decider

With `--decider agent`, and with either decider when a question has no recommendation, a one-off session answers once the wait passes. A zero wait then still holds the task until the answer, which a coordinator pass collects. The session has no tools. It reads the question, card, plan, recent updates and the asking worktree’s diff of tracked files, and picks a choice, writes its own answer or hands the question back. The author of its decision is `agent`.

- **Where:** the asking host, even with no free slot. When that host is unreachable, paused, held, signed out or at a limit, any other host that can run a diagnosis. Without the asking host the diff is missing, and the evidence says so.
- **Model:** the `decider` role (`launch-lines.md`).
- **Failure:** an invalid answer, a crash, a usage limit or ten minutes without one leaves the recommendation standing, with the cause in its reason. The same holds once passes have found no host to run it for ten minutes. Four run at once; further questions wait their turn. With no recommendation, a failed run leaves the question to the operator with a notice, and no host means waiting for one.
- **Handed back:** only the operator can resolve it. A notice says why.
- **Meanwhile:** an operator’s answer wins. A message or a changed setting drops the run, and the wait applies again. A restart of `engine serve` drops it and starts another.

Each run is recorded on the question’s thread as `decider-started`, then a decision or `decider-dropped`, `decider-failed` or `decider-handed-back`.

## Review and correct

`engine decisions [--repo <repo>] [--since <RFC3339>]` lists decisions and review digests newest first. Only entries printed successfully by this command count as seen in `engine summary`. Dashboard reads leave the count intact.

Use `engine overturn <decision-number> "<correction>"` or enter the correction in Decisions and press Overturn. The server records an operator update, withdraws queued work and returns reviewed tasks to running. Active executors read updates at step boundaries and idle sessions get a wake. Retry after an in-flight merge or integration finishes. For delivered work a separate repair carries both decisions and the undo cost even with automatic follow-ups disabled. Cancelled items and already corrected decisions refuse changes.
