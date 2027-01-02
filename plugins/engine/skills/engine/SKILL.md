---
name: engine
description: Summarize Engine work, start one task, load initiatives, prepare plans or run server and initiative sessions. Use build for local work outside Engine.
argument-hint: "summary | do <ask> | plan <ask> | server planner <plan> | server executor <task> | initiative <name> | planning <plan> | load <name>"
---

# Engine

Prepare writes the cards. A planner writes them only for a plan approved without cards.

Every plan, task, claim, message, ruling and merge request lives in the engine
server, through the `engine` CLI. GitHub holds only code, PRs
and CI. Never record plan state in issues, labels or repo files.

## Summary

For `summary` or a check-in, run `engine summary` once. Present
open questions, waiting rounds and stuck work first, running tasks by
initiative and plan second, then pending plans, their waits and unseen decisions. Keep question numbers,
item IDs, recommendations and progress. For evidence, run
`engine inbox --operator --after <cursor>` with the question number minus one. Change
nothing unasked.

## One-shot

For `do <ask>`, read the affected code and docs. Propose a plan if it needs several PRs. Ask first only open product questions. Write a full card as `references/cards.md` says. Run `engine do --repo <repo> --word <word> --title <title> --body-file <card> --request-key <key>` as operator. This approves and starts the work. Report the task name.

## Modes

| Mode | You are | Load |
| --- | --- | --- |
| `plan <ask>` | Preparing a plan and its cards with the operator | `references/plan.md`, then `references/cards.md` and `references/server.md` ("Read and write", "Two passes") |
| `server planner <plan>` | Alone, after approval, writing a plan's missing cards | `references/cards.md`, `references/server.md` |
| `server executor <task>` | Executing one task | the `build` skill (`../build/SKILL.md`, `../build/references/hard-stops.md`), then `references/server.md` |
| `initiative <name>` | The initiative's own session | `references/initiative.md` |
| `planning <plan>` | Drafting one plan with the operator, before approval | `references/planning.md` |
| `load <name>` | Any session that needs or adds to what an initiative knows | `references/documents.md` |

A kickoff's "server plan-source reference" is `references/server.md`.

## Work beyond your assignment

Your mode is your job, not a limit on access. Every session may read, edit
and coordinate the ordinary work of its repository, in any plan or
initiative or none, with the usual commands. Crossing a group adds no approval, reason or
flag. Do your assignment first. Check [permissions](references/permissions.md) before acting.

1. Read its latest card and thread (`engine updates <id>`).
2. Save over the version you read. On a conflict, keep the other change too.
3. If it affects a session at work, `engine tell <id> <text>`.

Approvals, the operator's stops and answers, overrides, pins, keys and
repository settings stay theirs, by any route. Only a task's own session
reports its state, evidence and merge requests.
Any session may retry a failed task (`--state todo`).

## Rules for planning and execution

1. **Work from the target repo.** First read its `AGENTS.md` (or `CLAUDE.md`) and
   always-load docs. The repo's rules win,
   except for overrides the operator agreed.
2. **Plans are never cited.** Plan and task IDs never appear in code, tests,
   docs, commit messages, PR titles or bodies.
3. **One task = one session = one worktree.** Task delivery opens one PR
   per task. For plan delivery, first load [its workflow](references/delivery.md).
4. **Server writes are versioned.** Edits and state changes take the current
   `--version`. Every write takes `--request-key <key>`; reuse the key to
   retry.
5. **GitHub is the host's `gh`,** as signed in.
6. **Leave plans and tasks unpinned.** [Cards](references/cards.md) name a
   tier, never a model.
