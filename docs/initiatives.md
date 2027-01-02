# Initiatives

> **Owns:** initiative records, rights, operation scope and dashboard pages. **Not here:** its files, startup context and measurements (`initiative-documents.md`), its page for people without engine and closing (`initiative-page.md`), plans and tasks (`control-server.md`), dropping and deleting them (`changing-work.md`).

## The record

An initiative is an item of kind `initiative`, ID prefix `n`, state `open` or
`closed` (read only), in one repository. It shares names, versions, updates, `engine tell`,
delete and restore with plans. Its body is the brief: Markdown, at most
`control.BriefWords` words. Replacing it takes the version it was read at, and
the brief it had at any version stays readable.

A finding is one thing learnt, open until someone closes it, with the evidence
if there is some (`initiative-curation.md`).

## Plans and ideas

A plan's `initiative` link holds order, idea status, result and lesson.
Reserve `plan` for tasks (`ItemsOfPlan`).

- Linking, unlinking and reordering work in every state without changing
  versions, approvals or launches.
- **Order** is a number for each plan from 1, renumbered in the transaction
  that changes it. A deleted plan keeps its slot for a restore.
- **An idea** is a plan in `prepare` without cards. It cannot be approved or
  run, and no summary lists it as waiting. `--idea=false` or its first card,
  created, moved in or restored, makes it an ordinary plan.
- **Work done outside engine** is an idea ended with `engine plan finish`,
  which needs its pull request, result and lesson.
- **Results and lessons** go on a finished or dropped plan only, which may
  join an initiative after it ended. `show` reports one without both. A plan dropped before it was approved needs neither: the
  drop's reason says why. A reopen clears both; the plan's thread keeps them.

Deleting an initiative closes its session and leaves its plans. Their links
stay but count for nothing (`linkOf`), so its ideas are ordinary plans
until a restore, which links again those that did not join another.

## In the dashboard

`#/initiatives` lists them and `#/initiatives/<id>` shows one
(`internal/ui/initiatives.go`). The only write is a comment
(`dashboard-writes.md`). An idea shows only there or, deleted, under the plan
list's Deleted.

- A file is only ever a download: checked whole, then sent with headers that
  stop a browser from showing it (`filePolicy`).
- Every plan list and report puts an initiative's plans together
  (`GroupPlans`; in the page, `grouped`).
- A round that waits for the operator goes in `Waiting`, never among what is
  stuck (`reports.md`).

## Who may do what

The operator does everything, and alone closes, reopens, finishes an idea and
chooses the session's host. Every session of the repository creates initiatives,
changes their records and page, directs their plans and cards, and moves a plan
other than its own in or out (`control-server.md`, "Session access"). It reads them less rounds' records and
documents, private notices and typed conversation, save an approval's quote.

The initiative's main and planning sessions (`initiative-sessions.md`) also have
the rights in `sessionRights`, such as approval on the operator's words and a
quiet hold per session. In their initiative they alone, beside the operator,
lift recovery's holds, redirect the operator's moves and drop a plan with an open
planning session (`directing.go`). Only the main session handles rounds.

## When you add an operation or a list

Operations refuse initiatives by default (`initiativeField`), and a list
of items or attempts leaves it out (the `work` and `workAttempt` conditions).

- Every operation goes in one class of `accessOps`.
- One that takes an initiative goes in `initiativeOps`. Unless it is a shared
  read or `sharedWork`, `sessionRights` lets its own session run it.
- Test for `plan` or `task`, never "not a task".
