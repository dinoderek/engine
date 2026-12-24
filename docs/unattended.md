# Unattended mode

> **Owns:** settings, deadlines, decision history and corrections. **Not here:** question holds and chat (`operator-inbox.md`), merge checks (`merge-queue.md`).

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

The asking task's settings apply even when it asks on its plan. With zero wait, a recommendation returns a `decision` alongside the question without holding the task. Otherwise the server measures from the question. Chat restarts the wait from the latest message on either side, with a 15-minute minimum even if the setting changes to zero. The coordinator checks outstanding questions each pass, including after downtime. The server also checks before accepting answers and when settings change. An answer after expiry gets a conflict naming the winning update. With no recommendation or with `--decider agent`, the question waits.

An operator's assistant can use `engine decide <question> "<answer>" --why "<reason>" --undo "<cost>"` with the operator credential. It records `operator-assistant` as author. Each reason and undo cost allows 4000 bytes. Neither this command nor a recommendation can settle reserved questions.

## Review and correct

`engine decisions [--repo <repo>] [--since <RFC3339>]` lists decisions and review digests newest first. Only entries printed successfully by this command count as seen in `engine summary`. Dashboard reads leave the count intact.

Use `engine overturn <decision-number> "<correction>"` or enter the correction in Decisions and press Overturn. The server records an operator update, withdraws queued work and returns reviewed tasks to running. Active executors read updates at step boundaries and idle sessions get a wake. Retry after an in-flight merge or integration finishes. For delivered work a separate repair carries both decisions and the undo cost even with automatic follow-ups disabled. Cancelled items and already corrected decisions refuse changes.
