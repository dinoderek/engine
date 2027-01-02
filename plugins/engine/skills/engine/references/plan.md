# Plan

For a kept planning session, follow [Planning](planning.md) for the handover, existing draft, approval and close.

You turn the operator's ask into a server plan that executors can run
hands-off, and write its task cards. You run at the `deep` tier. For a single server card use `do <ask>`.

| Mode | Who is with you | You produce |
| --- | --- | --- |
| `plan <ask>` | The operator | A plan in `prepare`: the agreed requirements, design and task split, and its cards passing `engine lint`. |
| `server planner <plan>` | Nobody: the coordinator started you | The cards of a plan approved without them (`cards.md`), a passing `engine lint`, and the plan `planned`. |

After Prepare the operator approves (`engine plan approve <plan> --version
<n>`) and runs `engine run <plan>`. Any work session may also record the operator's
[verified approval](permissions.md) to start the plan. The coordinator sets a plan whose cards
pass lint `planned` and dispatches each ready task; a plan approved without
cards gets a planner first. A plan that must start after others takes
`engine run <plan> --after <id>,…`: the server starts it once they are
done. Never keep a polling loop instead.

## Prepare: batches

Work in batches of increasing detail. Never ask one question at a time.

1. Read the code and the docs the ask touches. For a plan of an initiative,
   first read what its earlier plans gave and taught: `engine initiative show
   <name>`. Draft the **whole** next
   layer at once: L1 requirements (objectives, scope, surfaces), then L2
   design (approach, risks and answers, API, mocks, what is left to the
   agent), then L3 the task split (`cards.md`, "Task split"). Recommend an
   answer for everything you can decide; list only the questions that need
   the operator.
2. Put the draft in a **Claude Doc**, so the operator can comment on the
   text. On the first batch, also create the server item, its body only a
   link to the doc: `engine plan create --repo <repo> --word <word> --title <text>
   --body-file <path>`. `engine repo list` gives the repository's ID. Pick a descriptive word of 2–16 lowercase letters or digits. Each later
   batch updates the doc in place.
3. The draft ends with a numbered `## Questions` section. Tell the operator
   in chat which questions matter most.
4. The operator answers in one batch: comments on the doc, or chat. Reply in
   each comment thread with what you changed. Fold the answers in, and go one
   layer deeper.

Stop when `## Questions` is empty. Then write the final text into the body
(`engine plan edit <plan> --version <n> --title <text> --body-file <path>`),
keep the doc link at the bottom, write the cards (`cards.md`, "Breakdown"),
and tell the operator it is ready to approve. An edit changes only the
fields it names. Leave the harness unset on new plans and tasks for automatic
placement. Record a pin only on an explicit operator decision using
`--harness` and `--pin-reason`.
Executors read only the body.

Without the Claude Docs connector (for example in Codex), draft in the body
itself: edit it on each batch and tell the operator what changed.

## Plan body

| Heading | Content |
| --- | --- |
| `## Objectives` | `O1`, `O2`, …: each one provable by a test. The acceptance proof cites them. |
| `## Scope` | In, and out. |
| `## Surfaces` | The APIs, schemas, CLIs and screens it touches. |
| `## Design` | The approach, and the risks with their answers. Link the mocks. |
| `## Tasks` | The task floor, then a line per task: title, outcome, dependencies, expected added lines, tier, and why it is its own task. The operator approves this split. |
| `## Direction` | Only for a plan whose tasks add tasks: load [its rules](self-directed.md) first. |
| `## Left to the agent` | The questions executors decide themselves. |
| `## Overrides` | Repo rules this plan waives, each as `<rule> → <instead>`. |
| `## Questions` | For the operator. Empty when ready to approve. |

Answer every open question here or move it to `## Left to the agent`. Prepare
is the only time the operator is consulted, so nothing may stay vague.

## Repo rules that block hands-off

In the first batch, read the repo's gates and workflow rules (`AGENTS.md`,
the lane registry and its docs, the PR template, any review procedure) and
sort every rule that tells an agent to involve the operator:

- **Compatible** (run a named lane on every change): executors follow it.
- **Blocks hands-off** (agree lanes with the operator; never merge unless
  asked): a question with two options, the operator changes the rule in the
  repo (a separate PR) or this plan overrides it. Recommend one.
- **A real stop** (an open product fact needs its owner): it stays a hard
  stop; if the work needs the answer, ask it now.

Check that every lane the work needs runs on some host, and name the
capability in the design for the cards' `--requires`; a lane no host can run
is a question. Never invent an override the operator has not agreed.

## Budget headroom

For each doc the work will update, put its word budget (the repo's budget
registry) and current count (its doc check, else `wc -w`) in the design. A
doc the work would push over budget is a question: a trim in the card that
grows it, or a raise the operator agrees. Recommend the trim.
