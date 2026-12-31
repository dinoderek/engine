# Cards

You split a plan into tasks and write their cards: in Prepare with the
operator, for the `## Tasks` section and then the cards, or alone as a
planner, for a plan approved without cards.

## Task split

Every task pays a fixed cost for session start, context, gates, review, CI
and merge. `## Tasks` opens with the repo's **task floor**, the lower
quartile of recent finished tasks' session time. Run
`engine timeline floor --repo <id>` and give the floor in minutes and the
sample size. With no finished tasks, say so.

- **Split only for a reason:** work that can run in parallel; a distinct
  risk worth its own review (a migration, persisted data, a public surface);
  a different host capability or tier; or more than about 2000 added lines.
- **Merge the rest.** A card expected under about 400 added lines joins a
  neighbour, unless its risk, its host capability or acceptance is why it
  stands alone.
  Aim for 800 to 2000.
- **No task exists only to document or trim for another's change.** Docs
  change in the card that changes the behaviour. A trim goes in the first
  card that grows that doc, and every other card that grows it depends on
  that card.
- **Later tasks nobody can describe yet** get no card. The first tasks add
  them: load [the rules for such a plan](self-directed.md).
- **Acceptance** proves each objective end to end. In task delivery, a plan
  of about four tasks or fewer folds it into its last card; a larger plan,
  a plan whose tasks end in parallel, or a live or expensive proof, gets a
  final acceptance task. Plan delivery always has one.

## Card

On task creation supply `--word <word>` with 2–16 lowercase letters or digits describing the task. Edits keep the word. The operator, or a session other than its own, moves a task between plans with `engine task edit <task> --plan <plan>` or makes it a one-shot with `--alone`. Keep its card self-contained.

A card is a task's body plus fields set by flags. Headings are exact: lint
finds fields by them.

| Field | Where | Meaning |
| --- | --- | --- |
| Outcome | `## Outcome` | What the PR makes true, provable by a test. Required. |
| Decided | `## Decided` | Fixed by Prepare or earlier tasks; link the owning doc. |
| Open | `## Open` | A list of questions the executor decides without the operator. |
| Tests | `## Tests` | The claims to prove, and the layer each belongs in. Required. |
| Docs to update | `## Docs to update` | The owning docs the change touches. |
| Gates | `## Gates` | Lanes beyond the repo's default, for the paths touched. |
| Overrides | `## Overrides` | Only those this card adds to its plan's. |
| Depends on | `--depends <id>,<id>` | Tasks that must be `done` first. |
| Requires | `--requires <cap>,<cap>` | Host capabilities, such as `docker`, beyond the repository's own `requires` (`engine repo show`), which every task adds. |
| Tier | `--tier` | Optional. Empty means `standard`. |
| Harness pin | `--harness`, `--pin-reason` | Leave unset for automatic placement. Only the operator can add, change or clear a pin, with a reason. |

- **Open:** a product question belongs in the plan's `## Questions`, not
  here. Each open question has one owner card. Another card that depends on
  the answer lists it under **Decided** as `<question>: per <owner card>`,
  and depends on the owner.
- **Tier,** by the judgement the card needs, not by what it changes:
  - `deep`: the card that carries acceptance, and cards whose Open
    questions may lead to `review` rulings, that sit next to a hard-stop
    class, or that span several modules.
  - `standard`, the default (leave it empty): any card that needs judgement:
    verifying claims against code, Open questions even with a default,
    restructuring, or text a guard or the operator treats as binding.
  - `light`: only a card that spells out every edit and leaves nothing to
    decide: no Open questions, no facts to verify against code, no binding
    or locked text. Landing an already-reviewed PR, a listed rename or a
    version bump. A docs-only card is not light for being docs-only.

## Breakdown

In Prepare, once `## Questions` is empty; as a planner, for a plan approved
without cards. A plan that will run `--after` others gets no cards in
Prepare: the code will move, so its planner writes them.

1. Read the plan, its updates, the repo's `AGENTS.md`, and the code it
   touches. Reuse any card `engine task list <plan>` already shows.
2. Draft a card for each line of `## Tasks`; where the body has none,
   split by "Task split". A planner changes the split only where the code
   moved since Prepare, and tells the operator what changed (`engine tell
   <plan> --operator`). Each card stands alone: an executor reads the plan
   body and its card, never the chat or the doc. Give a card the
   split no longer needs another task's work with `engine task edit`, or
   remove it with `engine delete <task> --why <text>`. A planner deletes
   only its own plan's cards that never ran, and drops one that did (`engine drop`).
3. The card that carries acceptance is the sole terminal task: every other
   task of the plan is its direct or transitive dependency. In plan
   delivery, omit task PR and merge instructions from intermediate cards.
4. **Write in two passes** (`server.md`, "Planner"): create every card,
   then add dependencies and owner card IDs.
5. **Lint** with `engine lint <plan>` (cycles, outcome and tests, shared
   open questions, the terminal task) until it passes.
6. A rule that blocks hands-off and that no override covers, or a budget
   that would overflow, is a question in Prepare and a planner's hard
   stop: ask (`server.md`, "Planner"). To judge either as a planner, load
   `plan.md`, "Repo rules that block hands-off" and "Budget headroom".
7. A planner sets the plan `planned` and ends the session (`server.md`,
   "Planner"). The server tells the operator of other sessions' changes to
   approved cards.
