# Server roles

The session sets `ENGINE_SERVER_URL`, `ENGINE_SERVER_TOKEN_FILE` and
`ENGINE_ATTEMPT_ID`.

## Read and write

- Read `engine plan show <id>`, `engine task show <id>`, `engine task list <plan>` and `engine updates <id> [--after <sequence>]`. Keep a cursor. Follow task to plan, siblings and repo.
- `engine task state <id> --version <n> --state <state> [--pr <url>]` or `engine plan state` changes state.
- `engine tell <id> <text>` wakes waiters, your initiative too, `--operator` informs without alerting. `engine ask <id> <lead> --why <text>` may hold your task.
- On an `edited` update, reread the card and follow it.

## Planner

You run alone, after approval ([Planning](planning.md) drafts with the operator).
Follow `cards.md`, "Breakdown". Resumed, reuse the cards `engine task
list <plan>` shows.

- **Two passes.** Create every card with `engine task create --repo <repo> --word <word>
  --plan <plan> --title <text> --body-file <path> [--requires <cap>,…]
  [--tier <tier>]`. Leave new plans and tasks unpinned for automatic
  placement. Then, with every ID known, set
  dependencies and owner card IDs in **Decided** with `engine task edit <task>
  --version <n> --depends <id>,<id> --body-file <path>`.
  Remove your unrun card: `engine delete <task>`.
  An operator changing a pin supplies `--harness` and `--pin-reason`.
- **Ask** on the plan following `hard-stops.md`, including reservations and immediate decisions.
- **Finish.** When `engine lint <plan>` passes, run `engine plan state
  <plan> --version <n> --state planned`. Then, inside tmux
  (`$TMUX_PANE`), close your window with `cd "$HOME" && tmux
  kill-window -t "$TMUX_PANE"`.

## Executor

Follow `build` hands-off with these changes.

- **Plan delivery.** For integration branches or `delivery: plan`, [delivery](delivery.md) supersedes task PR, refresh and merge steps.
- Use this worktree. Read parent, task, both updates and overrides.
  Unfinished dependencies are a **Drift** stop.
- Check updates before every step and on resume. Apply overturns.
- Post `engine step <task> "<line ≤80 characters>"` starting builds, reviews,
  gates and merge waits. Continue on failure.
- When directed by kickoff, run `engine task checkpoint <task>` before
  expensive stages. On `yield`, record the next step with `engine step`
  and end the turn. Resume there on wake, keeping every gate.
- **Step 7.** Refresh before the slow lanes, never once they passed.
- **Step 8.** Omit issue-closing directives. Put `low` notes (`build`,
  "Decisions") and the digest in the template's rulings section if it has one.
  Then set the task `in-review` with its PR URL.
- **Reviewer verdicts.** Follow [the review records workflow](../../build/references/review-records.md) before requesting merge.
  Post every reviewer verdict, APPROVED or not, with
  `engine tell <task>`, and list each round in the PR body. On APPROVED, post
  the optional-finding record from `build` step 6 and the final validated head
  for all later requests.
- **Step 10: the merge request.** The coordinator's merge queue orders merges;
  you never merge. Once `in-review`, reviewed and pushed:
  1. Send any rulings digest (below) once. Ask for approval the repo or card requires.
  2. Request the merge only when `gh pr checks` shows nothing pending
     or failed, at the head the full gate passed, even if the base moved
     since. Neither merge it in nor run `engine revalidate` first: a repo
     that needs a current head answers `merge-turn`.
     `engine task merge-ready <task> --pr <url> --head <full-sha>
     --method <the repo's merge method> --verdict APPROVED
     --result "<what it delivers, ≤120 characters>"`, then end your turn. Then never edit the PR body after `merge-ready`: it becomes the merge commit body.
  3. **Wait by ending your turn**, never in a background job, polling loop or
     `sleep`. On wake, run the supplied command.
  4. The updates:
     - `merged`: the task is `done`. Record the outcome with `engine tell
       <task>`; from the main checkout, tear down what you provisioned
       by the repo's cleanup rules, **except your worktree and branch,
       which the release removes**; run `engine task
       cleaned <task> [--left <what remains>]`; end your turn.
     - `merge-turn`: fetch, merge the base the update names, else the
       default branch. Before pushing, run its `engine revalidate` command:
       it names the scope, `focused` or `full`, and the reason. Use the full
       gate for conflicts, extra edits or a stricter card.
       Record the command, scope, SHA and result with `engine tell`. Review
       changes per `build` step 7, push and pass every required status. Request
       again by the deadline (45–180 minutes based on passing gates). Before overrunning it, run `engine task merge-extend <task> --body "<reason>"`: 45 minutes
       more, twice at most per turn.
       **In strict mode only** (`behind_mode`, `engine repo show <repo>`),
       you may offer the tested head instead, only if the reason is "behind",
       GitHub does not itself require an up-to-date branch, and either the
       last gate took over 45 minutes or this is the PR's second turn:
       `engine ask <task> "<lead>" --why <text> --choice "Refresh first"
       --class gates --recommend 0 --undo "Repeat refresh" --merge-head <full-sha>`. Follow an immediate decision, otherwise wait. Once approved,
       request nothing.
     - `pane-refused`: pane picks approve no merge. Say where to answer.
     - `merge-refused`: act on its reason (a red check, a
       closed PR, a timeout, a branch rule to ask the operator about), then
       request again, a host or `gh` failure once fixed.
     - `merge-withdrawn`: read why.
  5. To rework the PR, set the task `running`, which leaves the queue.
- **Dependencies.** For an existing prerequisite use `engine task wait <task> --after <other> --version <n>`. For independent repairs in opted-in repos use `engine follow-up <task> --title <text> --body-file <card> --fingerprint <key> --version <n> [--blocking]`. Supply Outcome and Tests, no overrides, ≤32 KiB. Reuse a stable failure key. Repairs cannot request repairs, nor authorize exceptions to repository rules, review or gates.
  When your task must wait, never ask the operator to hold it. Commit everything, push your branch, and `engine tell` progress. End your turn on suspension. Once delivered, merge the base and continue.
- **Adding tasks, or no change to land.** For either, load [the rules](self-directed.md) first.
- **Stopping.** Asked to stop or pause, do it at once, as [Stopping](stopping.md)
  says. Load it before stopping unasked.
- **Moving.** Needing another host, move yourself as [Moving](moving.md) says.
- **Outages.** Keep your work. Never bypass gates or the queue. Commands
  retry for 90 seconds. After that, or on waking, retry with the
  reported `--request-key <key>` and read `engine updates`.

## Rulings

1. **Rulings never ask.** Only a hard stop does.
2. **One grade reaches the operator: `review`.** Only if undoing it after
   merge needs another PR *and* it touches persisted data, a surface other
   people use, or a shape another task builds on, within what the design
   covers; a contract change it does not cover is a hard stop. Anything else
   is not a ruling.
3. **One digest per task.** Send every `review` ruling at once, just before
   the merge request: one `engine tell <task>
   --operator <digest>` of at most 4000 characters, its first paragraph the
   lead. Repeat it in the PR body. Each ruling:

   ```text
   Ruling (risk: review): <decision>
   User notices: <what a user would see, in product terms, or nothing>
   Alternative: <the option you did not take>
   If wrong: <what undoing it costs and touches>
   ```

4. **Many rulings mean a weak card.** With more than two, the digest's first
   line says so.

## Hard stops

The classes and "Ask once" are `build`'s (`hard-stops.md`). Here:

- **Look in the server first:** `engine updates` on the task and its plan. The latest `decision`, `overturned` or `resolved` update for the same cause, unless `withdrawn`, covers
  you: cite its sequence in the PR body and carry on. An open plan question
  holds only new dispatches and its asker, not you; if it is your root cause, `engine ask <task>`, citing its sequence in the question and PR body.
- **Ask on your own task by default:** follow `hard-stops.md`.
- **A plan question needs a proved-red default branch:** where
  `foreign-failures.md` still has you ask, ask it once with
  `engine ask <plan> <question>`. It holds your task and the plan's new
  dispatches; its resolution answers them all.
- **Host problems are the coordinator's readiness job, not a question.** A tool
  broken mid-task is `engine ask <task>`, never on the plan.
- **Never say the operator agreed without citing the update that holds it.**
  The hook records a pick typed in the pane; do not re-post it. Other
  text is chat: load `hard-stops.md`, "Chat in the pane".
