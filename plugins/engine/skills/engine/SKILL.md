---
name: engine
description: Summarize Engine work, start a one-shot task (do), load an initiative, prepare a server plan or run as server planner, server executor or an initiative's session. Use build for local work outside Engine.
argument-hint: "summary | do <ask> | plan <ask> | server planner <plan> | server executor <task> | initiative <name> | load <name>"
---

# Engine

Prepare writes the cards. A planner writes them only for a plan approved without cards. The coordinator runs each card in its own session through merge. Only hard stops interrupt execution.

Every plan, task, claim, message, ruling and merge request lives in the engine
server, read and written with the `engine` CLI. GitHub holds only code, PRs
and CI. Never record plan state in issues, labels or repo files.

## Summary

For `summary` or an operator check-in, run `engine summary` once. Present
open questions, waiting rounds and stuck work first, running tasks grouped
by initiative and plan second, then pending plans and their waits. Include unseen decisions. Keep question numbers,
item IDs, recommendations and progress. For evidence, run
`engine inbox --operator --after <cursor>` with the question number minus one. Read only: change
nothing unasked.

## One-shot

For `do <ask>`, read the affected code and docs. Propose a plan if the work needs multiple PRs. Ask first only about open product questions. Write a full card following `references/cards.md`, including Outcome and Tests. Pick a descriptive word and run `engine do --repo <repo> --word <word> --title <title> --body-file <card> --request-key <key>` as operator. This approves and starts the work. Report the task name and summarize the card.

## Modes

| Mode | You are | Load |
| --- | --- | --- |
| `plan <ask>` | Preparing a plan and its cards with the operator | `references/plan.md`; for the task split and the cards, `references/cards.md` and `references/server.md` ("Read and write", and "Two passes" under "Planner") |
| `server planner <plan>` | Writing the cards of a plan approved without them, alone | `references/cards.md`, `references/server.md` |
| `server executor <task>` | The executor of one task | the `build` skill (`../build/SKILL.md`, `../build/references/hard-stops.md`), then `references/server.md` |
| `initiative <name>` | The initiative's own session | `references/initiative.md` |
| `load <name>` | Any session that needs an initiative's context | `references/documents.md` |

The coordinator's kickoff reads "Use the engine skill's server `<role>`
mode for `<id>`" and names the "server plan-source reference": that is
`references/server.md`. A reviewer an executor spawns uses the `build`
skill's `review` mode.

## Rules for planning and execution

1. **Work from the target repo.** Read its `AGENTS.md` (or `CLAUDE.md`) and
   what it says to always load before anything else. The repo's rules win,
   except where an override the operator agreed says otherwise.
2. **Plans are never cited.** Plan and task IDs never appear in code, tests,
   docs, commit messages, PR titles or bodies.
3. **One task = one session = one worktree.** Task delivery opens one PR
   per task. For plan delivery, load [the delivery workflow](references/delivery.md)
   before planning or executing.
4. **Server writes are versioned.** Read an item's current `version` before
   an edit or state change. Every write takes `--request-key <key>`; reuse
   the key when retrying an uncertain delivery.
5. **GitHub is the host's `gh`,** with its configured sign-in.

## Backend selection

Leave plans and tasks unpinned. For an operator's pin, load
[Cards](references/cards.md).

## Tiers

Cards name a tier, never a model: `deep`, `standard` or `light`. Host config
turns a tier into a model and effort level, and the coordinator starts each
session on it. Planners and reviewers run on their own roles, which host
config sets too.
