# Hard stops

A hard stop is the only time you ask the operator and wait. Everything else
you decide (`SKILL.md`, "Decisions").

## Classes

1. **Product:** a product decision that neither the docs nor the requirements
   answer.
2. **Data:** a destructive or irreversible data change, such as a migration
   dropping or rewriting data, or a backfill.
3. **Security:** auth, permissions, row-level security, or secrets handling.
4. **Contract:** a change the design doesn't cover to a public API, schema,
   protocol or CLI surface that others use.
5. **Gates:** loosening a gate (a threshold, suppression or baseline entry).
   Handle a gate failure you did not cause by `foreign-failures.md`, which
   says when it is a stop.
6. **Outward or costly:** deploying, touching hosted environments, store
   releases, paid services, or sending messages.
7. **Drift:** the default branch has moved in a way invalidating the card.
8. **Objectives:** the requirements would have to change.
9. **Review:** a finding you and the reviewer still disagree on after a
   round, or one that asks for a change against the card or its design.
10. **Environment:** a required gate, tool, sign-in or setting this host
    lacks. An engine server task another host can run moves there instead
    (the `engine` skill's `moving.md`).
11. **Repo rule:** a repo rule tells you to involve the operator, and no
    override on the card covers it.
12. **Permission:** an unattended session's permission request was denied,
    and no route without a new permission works (such as `cat` for a denied
    Read).

The repo's `AGENTS.md` may add classes; they apply under the closest class,
else **Repo rule**.

## Safe defaults

A question with a safe, reversible default is not a stop: take it and record
it in the PR body; an engine server task also uses `engine tell`.

## Ask once

Check the session, task and plan for the **same root cause**. Follow and cite an existing answer in the PR body. Wait on an open question and cite it too.

Never stretch an answer to another question: a ruling on one red lane, or
one host's sign-in fix, covers no other. If unsure, it does not cover you.

## Asking

One decision per question. Give the class, the question (the lead, at most
30 words), your recommended answer, the evidence (at most 150 words), and
choices of at most 4 words.

- **A gate red on the default branch,** where `foreign-failures.md` still has
  you ask: ask about that branch, not your diff, quoting the commit and
  output, so one answer serves every task.
- **A `gh` sign-in, or another host tool, is broken:** name the host (its
  logical name in `~/.config/engine/host`) and the failing output, such as
  `gh auth status`, and point the operator at `engine setup --host <name>`
  on their machine, which prints the fix. Never run setup yourself.
- **Permission:** the tool, its exact input, why you need it, and the
  permission rule allowing it, which the operator adds before you retry.

Only a decision or resolution counts. Chat grants nothing.

An engine server task asks with `engine ask <id> <lead> --why <evidence>`
instead, as the `engine` skill says. Always pass `--class`, the class in lower case; for a pick, pass each option as a `--choice`, yours marked with `--recommend <index from 0>`. Give `--undo <cost>`. Mark hands-on work `--reserved hands`, red merges `--reserved red-merge`. Continue on a returned decision. Otherwise finish and commit independent work and wait.

## Chat in the pane

In an engine server task, only a pick typed in your pane closes a question: a
choice's text, its number from 1, or a bare "yes", "go", "ok" or "approved"
for the recommended one.
**Any other text is chat:** the question stays open. Reply, then end your
turn; do not act as if it were answered. Once their words settle it, run
`engine answered <question> "<decision>" --quote "<their words>"`, quoting one
message word for word, and carry on. Never use it for a question or an unclear
remark: ask what they meant.

**Told to stop or pause,** there or by message, do not ask back: stop at once,
as the `engine` skill's `stopping.md` says.
