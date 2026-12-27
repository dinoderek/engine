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

A finding is one thing learnt that the initiative should take in. It stays
open until the operator closes it; at most `control.OpenFindings` are open.

## Plans and ideas

A plan's `initiative` link holds order, idea status, result and lesson.
Reserve `plan` for tasks (`ItemsOfPlan`).

- Linking, unlinking and reordering work in every state without changing
  versions, approvals or launches.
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

Deleting an initiative leaves its plans. Their links stay stored but count for
nothing (`linkOf`), so its ideas are ordinary plans meanwhile, and a restore
links again those that did not join another.

## Files and measurements

`file put` adds a version under a relative path without `..`. The server
checks the whole hash before listing it and sweeps abandoned parts after
24 hours on writes. `file get` defaults to the latest version on stdout.
Use `--version` for an earlier one. `file rm` hides every version until
the operator runs `file restore`. All versions count towards the initiative
limit, including hidden ones. See `control.InitiativeFileLimit` and
`control.InitiativeBytesLimit`. For shared storage and backups load
`run-archive.md`.

`measure add` records a reading with its conditions and command. A file
reference pins its version. `show` uses each name's first reading for start,
the latest for now, and `measure target` for the goal. Units stay fixed.

## Who may do what

The operator's credential does everything. The initiative's own session
and its plans' planners and executors can manage files and measurements.
Only the operator can restore a hidden file. Linked plan sessions can
also read the initiative, brief and thread and record findings. Other
plans' sessions see nothing of it, not even that it exists.

## When you add an operation or a list

Operations refuse initiatives by default (`initiativeField`), and a list
of items or attempts leaves it out (the `work` and `workAttempt` conditions).

- An operation that takes an initiative goes in `initiativeOps`, and in
  `sessionInitiativeOps` if its plans' sessions may run it.
- A new operation is classified in `initiative_walk_test.go`, which fails until
  it is.
- Test for `plan` or `task`, never for "not a task".
