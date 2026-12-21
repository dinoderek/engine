---
name: engine
description: Summarize Engine work and run its server roles. Use for an Engine status update, open questions, stuck work or pending plans, or when the operator asks you to plan work for engine as a server plan (Prepare), when you are started as a server planner (`server planner p<n>`) or server executor (`server executor t<n>`, or "Use the engine skill's server executor mode for t<n>"). For one task outside engine, use the `build` skill.
argument-hint: "summary | plan <ask> | server planner <plan> | server executor <task>"
---

# Engine

Engine builds a plan hands-off. The operator and an agent agree the *what*,
the *how* and the task split (Prepare), and that agent writes the task
cards. A planner writes them only for a plan approved without cards. The
coordinator inside `engine serve` runs each task in its own session through
to a merged PR. The operator is pulled in only by a hard stop.

Every plan, task, claim, message, ruling and merge request lives in the engine
server, read and written with the `engine` CLI. GitHub holds only code, PRs
and CI. Never record plan state in issues, labels or repo files.

## Summary

For `summary` or an operator check-in, run `engine summary` once. Present
open questions and other items needing attention first, running tasks grouped
by plan second, then pending plans and their waits. Keep the question numbers,
item IDs, recommendations and progress counts. For evidence, run
`engine inbox --operator --after <cursor>` with the question number minus one. This is a read-only mode. Leave answers,
acknowledgements and workflow changes to an explicit request.

## Modes

| Mode | You are | Load |
| --- | --- | --- |
| `plan <ask>` | Preparing a plan and its cards with the operator | `references/plan.md`; for the task split and the cards, `references/cards.md` and `references/server.md` ("Read and write", and "Two passes" under "Planner") |
| `server planner <plan>` | Writing the cards of a plan approved without them, alone | `references/cards.md`, `references/server.md` |
| `server executor <task>` | The executor of one task | the `build` skill (`../build/SKILL.md`, `../build/references/hard-stops.md`), then `references/server.md` |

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

Leave plans and tasks unpinned for automatic placement. For an
operator-directed pin, load [Cards](references/cards.md).

## Tiers

Cards name a tier, never a model: `deep`, `standard` or `light`. Host config
turns a tier into a model and effort level, and the coordinator starts each
session on it. Planners and reviewers run on their own roles, which host
config sets too. Never write a model name into a card.
