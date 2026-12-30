# Initiatives

> **Owns:** initiative records, rights, operation scope and dashboard pages. **Not here:** its files, index and measurements (`initiative-documents.md`), its page for people without engine and closing (`initiative-page.md`), plans and tasks (`control-server.md`), dropping and deleting them (`changing-work.md`).

## The record

An initiative is an item of kind `initiative`, ID prefix `n`, state `open` or
`closed` (read only), in one repository. It shares names, versions, updates, `engine tell`,
delete and restore with plans. Its body is the brief: Markdown, at most
`control.BriefWords` words. Replacing it takes the version it was read at, and
the brief it had at any version stays readable.

A finding is one thing learnt, open until the operator or the initiative's
session closes it.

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

The operator does everything, and alone restores a hidden file, closes and
reopens. The initiative’s main and planning sessions (`initiative-sessions.md`) have the rights in
`sessionRights`: its records and page, its open plans and their cards, their
records, how one ended, a plan stop it may undo, its tasks' stop, resume and move,
approval on the operator's words, and a quiet hold per session. It tells any plan or
task of its repository. What it does to an approved plan needs no approval: the
operator gets a notice (`tellDirected`). Theirs alone: dropping that plan, a text with overrides,
pins, keys, priorities, resuming what they stopped.
Only the main session handles rounds. A session of one of its plans tells it, records
findings, and manages files and measurements. Other sessions of the
repository read it (`control-server.md`), less rounds' records and documents, private notices
and typed conversation, save an approval's quote.

## When you add an operation or a list

Operations refuse initiatives by default (`initiativeField`), and a list
of items or attempts leaves it out (the `work` and `workAttempt` conditions).

- Every operation goes in one class of `accessOps`.
- One that takes an initiative goes in `initiativeOps`. Unless it is a shared
  read, `sessionRights` lets its own session run it, `sessionInitiativeOps` its
  plans'.
- Test for `plan` or `task`, never "not a task".
