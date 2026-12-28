# Initiatives

> **Owns:** initiative records, files, measurements, rights and operation scope. **Not here:** plans and tasks (`control-server.md`), dropping and deleting them (`changing-work.md`).

An initiative ties plans to a goal. `engine initiative show <name>` gives a
new session what it needs to carry on. `engine init --help` lists commands.

## The record

An initiative is an item of kind `initiative`, ID prefix `n`, state `open` or
`closed`, in one repository. It shares names, versions, updates, `engine tell`,
delete and restore with plans. Its body is the brief: Markdown, at most
`control.BriefWords` words. Replacing it takes the version it was read at, and
the brief it had at any version stays readable.

A finding is one thing learnt that the initiative should take in, open until
the operator or the initiative's session closes it. At most
`control.OpenFindings` are open.

## Plans and ideas

A plan's `initiative` link holds order, idea status, result and lesson.
Reserve `plan` for tasks (`ItemsOfPlan`).

- Linking, unlinking and reordering work in every state without changing
  versions, approvals or launches.
- **Order** is a number for each plan from 1, renumbered in the transaction
  that changes it. A plan placed at a taken number goes before the one there.
  A deleted plan keeps its slot for a restore; reads number the others.
- **An idea** is a plan in `prepare` without cards. It cannot be approved or
  run, and no summary lists it as waiting. `--idea=false` or its first card,
  created, moved in or restored, makes it an ordinary plan.
- **Work done outside engine** is an idea ended with `engine plan finish`,
  which needs its pull request, result and lesson.
- **Results and lessons** go on a finished or dropped plan only, which may
  join an initiative after it ended. One without both is reported by `show`,
  never refused. A plan dropped before it was approved needs neither: the
  drop's reason says why. A reopen clears both; the plan's thread keeps them.

Deleting an initiative closes its session and leaves its plans. Their links
stay stored but count for nothing (`linkOf`), so its ideas are ordinary plans
until a restore, which links again those that did not join another.

## Files and measurements

`file put` adds a version under a relative path without `..`. The server
checks the whole hash before listing it and sweeps abandoned parts after
24 hours on writes. `file rm` hides every version until
the operator runs `file restore`. All versions count towards the initiative
limit, including hidden ones. See `control.InitiativeFileLimit` and
`control.InitiativeBytesLimit`. For shared storage and backups load
`run-archive.md`.

`measure add` records a reading with its conditions and command. A file
reference pins its version. `show` uses each name's first reading for start,
the latest for now, and `measure target` for the goal. Units stay fixed.

## Who may do what

The operator does everything, and alone restores a hidden file. The
initiative's own session (`initiative-sessions.md`) has the rights in
`sessionRights`: its records and rounds, what of its plans is not approved yet,
how one ended, a stop it may undo, and approval on the operator's words. It reads what their cards
depend on. A session of one of its plans reads its brief and thread, records
findings, and manages files and measurements. Any other plan's session sees
nothing of it, not even that it exists.

## When you add an operation or a list

Operations refuse initiatives by default (`initiativeField`), and a list
of items or attempts leaves it out (the `work` and `workAttempt` conditions).

- An operation that takes an initiative goes in `initiativeOps`, in
  `sessionRights` if its own session may run it, and in `sessionInitiativeOps`
  if its plans' may.
- A new operation is classified in `initiative_walk_test.go`, which fails until
  it is.
- Test for `plan` or `task`, never for "not a task".
