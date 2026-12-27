# Initiatives

> **Owns:** an initiative's records: its brief, its plans' and ideas' order, results and lessons, its findings, who may read or write them, and how other operations treat it. **Not here:** plans and tasks themselves (`control-server.md`), dropping and deleting them (`changing-work.md`).

An initiative is a goal reached through several plans, where later plans
depend on what earlier ones teach. `engine initiative show <name>` gives a new
session everything it needs to carry on. `engine initiative --help` lists the
commands; `init` is an alias.

## The record

An initiative is an item of kind `initiative`, ID prefix `n`, state `open` or
`closed`, in one repository. It shares names, versions, updates, `engine tell`,
delete and restore with plans. Its body is the brief: Markdown, at most
`control.BriefWords` words. Replacing it takes the version it was read at, and
the brief it had at any version stays readable.

A finding is one thing learnt that the initiative should take in. It stays
open until the operator or the initiative's session closes it; at most `control.OpenFindings` are open.

## Plans and ideas

A plan points to its initiative through its own field, `initiative`
(`control.InitiativeLink`), never through `plan`: that means a task's plan, and
`ItemsOfPlan` returns whatever has it. The link holds the order, whether the
plan is an idea, its result and its lesson.

- **It is not part of the card.** Linking, unlinking and reordering work in
  every state and bump no version, so an approval or a launch in flight stands.
- **Order** is a number for each plan from 1, renumbered in the transaction
  that changes it. A plan placed at a taken number goes before the one there.
  A deleted plan keeps its slot for a restore; reads number the others.
- **An idea** is a plan in `prepare` without cards. It cannot be approved or
  run, and no summary lists it as waiting. `--idea=false` makes it an ordinary
  plan, and so does its first card, however it arrives: created, moved in or
  restored.
- **Work done outside engine** is an idea ended with `engine plan finish`,
  which needs the pull request, the result and the lesson.
- **Results and lessons** go on a finished or dropped plan only, which may
  join an initiative after it ended. One without both is reported by `show`,
  never refused. A plan dropped before it was approved needs neither: the
  drop's reason says why. A reopen clears both; the plan's thread keeps them.

Deleting an initiative closes its session and leaves its plans. Their links stay stored but count for
nothing (`linkOf`), so its ideas are ordinary plans meanwhile, and a restore
links again those that did not join another.

## Who may do what

The operator's credential does everything. The initiative's own session
(`initiative-sessions.md`) has the rights in `sessionRights`, and no other: its
brief, findings and thread, what of its plans is not approved yet, and a stop of
an approved one, which it may then run again. It reads what their cards depend
on. A session of one of its
plans reads it, its brief and thread, and records findings. Any other plan's
sees nothing of it, not even that it exists.

## When you add an operation or a list

An initiative is neither a plan nor a task, and no pass coordinates it. By
default an operation that names one is refused (`initiativeField`), and a list
of items or attempts leaves it out (the `work` and `workAttempt` conditions).

- An operation that takes an initiative goes in `initiativeOps`, in
  `sessionRights` if its own session may run it, and in `sessionInitiativeOps`
  if its plans' may.
- A new operation is classified in `initiative_walk_test.go`, which fails until
  it is.
- Test for `plan` or `task`, never for "not a task".
