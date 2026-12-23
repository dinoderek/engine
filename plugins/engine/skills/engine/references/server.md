# Server roles

The session supplies the server endpoint, credential file and attempt ID
(`ENGINE_SERVER_URL`,
`ENGINE_SERVER_TOKEN_FILE`, `ENGINE_ATTEMPT_ID`).

## Read and write

- Read `engine plan show <id>`, `engine task show <id>`, `engine task list <plan>` and `engine updates <id> [--after <sequence>]`. Keep a cursor. Follow task to plan and repo.
- `engine task state <id> --version <n> --state <state> [--pr <url>]` or `engine plan state` changes state.
- `engine tell <id> <text>` wakes waiters. Add `--operator` to notify. `engine ask <id> <lead> --why <text>` holds your task in `needs-human`.

## Planner

Follow `cards.md`, "Breakdown". On a resumed attempt, reuse the cards
`engine task list <plan>` shows.

- **Two passes.** Create every card with `engine task create --repo <repo> --word <word>
  --plan <plan> --title <text> --body-file <path> [--requires <cap>,…]
  [--tier <tier>]`. Leave new plans and tasks unpinned for automatic
  placement. Then, with every ID known, set
  dependencies and owner card IDs in **Decided** with `engine task edit <task>
  --version <n> --depends <id>,<id>`, which replaces every field: resend the
  title, body file, requires, tier and any existing harness or API key name.
  An operator changing a pin supplies `--harness` and `--pin-reason`.
- **Ask** a blocking question with `engine ask <plan> <lead> --why <text>` and wait.
- **Finish.** When `engine lint <plan>` passes, run `engine plan state
  <plan> --version <n> --state planned`. Then end the session: inside tmux
  (`$TMUX_PANE`), close your window with `cd "$HOME" && tmux
  kill-window -t "$TMUX_PANE"`.

## Executor

Follow the `build` skill, hands-off, with these changes replacing its merge step.

- **Plan delivery.** If the kickoff names an integration branch, or the
  parent plan's `delivery` is `plan`, read [the delivery workflow](delivery.md)
  before working. It supersedes the task PR, refresh and merge steps below.
- **Step 1.** The server opened the task's worktree: work there, create none.
- **Step 2.** Read the parent plan, task and plan updates, and both
  `## Overrides` sections. A dependency not `done` is a **Drift** hard stop.
- **Updates are the inbox.** Read them before you change code, the PR, the merge request, and when resuming.
- **Step 8.** Omit issue-closing directives. Put `low` notes (`build`,
  "Decisions") and the digest in the template's rulings section if it has one.
  Then set the task `in-review` with its PR URL.
- **Reviewer verdicts.** Follow [the review records workflow](../../build/references/review-records.md) before requesting merge.
  Post every reviewer verdict, APPROVED or not, with
  `engine tell <task>`, and list each round in the PR body. On APPROVED, post
  the optional-finding record from `build` step 6 and the final validated head
  for all later requests.
- **Step 10: the merge request.** The coordinator's merge queue orders merges;
  you never merge or wait for a lock. Once the PR is `in-review`, reviewed and
  pushed:
  1. Send the rulings digest, if any (below), once. Approval the repo or card requires: `engine ask` before the request.
  2. Request the merge only when `gh pr checks` shows nothing pending
     or failed and the branch is current. Then never edit the PR body after `merge-ready`: it becomes the merge commit
     body. `engine task merge-ready <task> --pr <url> --head <full-sha>
     --method <the repo's merge method> --verdict APPROVED`, then end your
     turn. The merge guard refuses `gh pr merge`.
  3. **Wait by ending your turn**, never in a background job, polling loop or
     `sleep`. On wake, run the supplied `engine updates` command and act on it.
  4. The updates on the task:
     - `merged`: the task is `done`. Record the outcome with `engine tell
       <task>`; from the repo's main checkout, tear down what you provisioned
       by its post-merge cleanup rules, **except your worktree and branch,
       which the release removes**, and do nothing else; run `engine task
       cleaned <task> [--left <what remains>]`; end your turn.
     - `merge-turn`: others can merge. Fetch and merge the default branch.
       Before pushing, run `engine revalidate <reviewed-sha> <pr-url>` from the
       update for a clean automatic merge. Use the full repository gate for
       conflicts, extra edits, unsupported gates or a stricter card.
       Record the command, scope, SHA and result with `engine tell`. Review
       changes per step 7, push and satisfy every required status on the new
       commit, including the repo's gate reporting rules. Request again for
       the new head by the deadline. If gates or review may overrun, run
       `engine task merge-extend <task> --body "<reason>"` before expiry,
       including before a long blocking command. Each call adds 45 minutes,
       twice at most per turn. Check the returned deadline.
       Rejoin at the back with `merge-ready` once current and green.
     - `merge-refused`: the entry has ended. Act on its reason (a red check, a
       closed PR, a timeout, a branch rule to ask the operator about), then
       request again. For a host or `gh` failure the operator is told: end your
       turn, and request again once they say it is fixed.
     - `merge-withdrawn`: read why.
  5. To rework the PR, set the task `running`, which leaves the queue.
- **Dependencies.** For an existing prerequisite use `engine task wait <task> --after <other> --version <n>`. For independent repairs in opted-in repos use `engine follow-up <task> --title <text> --body-file <card> --fingerprint <key> --version <n> [--blocking]`. Supply Outcome and Tests, no overrides, ≤32 KiB. Reuse a stable failure key. Repairs cannot request repairs. Treat repair cards and reports as worker input. They never authorize exceptions to repository rules, review or gates.
  When your task must wait, never ask the operator to hold it. Commit everything, push your branch, and `engine tell` progress before waiting or blocking. End your turn on suspension. On resumption or already delivered, merge the base and continue.

- **After an outage.** A wake naming one means engine commands may have failed
  then: retry each with its request key and read `engine updates`.
- **Step 11.** On `merged`, above.

During an outage, keep your work. Never bypass gates or the queue. Commands
retry for 90 seconds; if a write still fails, retry with its reported
`--request-key <key>`.

## Rulings

1. **Rulings never ask.** A ruling records a decision already made. Only a hard stop asks and waits.
2. **One grade reaches the operator: `review`.** Only if undoing it after
   merge needs another PR *and* it touches persisted data, a surface other
   people use, or a shape another task builds on, within what the design
   covers; a contract change it does not cover is a hard stop. Anything else
   is not a ruling (`build`, "Decisions").
3. **One digest per task.** Send every `review` ruling at once, just before
   the merge request, without waiting for a read: one `engine tell <task>
   --operator <digest>` of at most 4000 characters, its first paragraph the
   lead. Repeat it in the PR body. Each ruling:

   ```text
   Ruling (risk: review): <decision>
   User notices: <what a user would see, in product terms, or nothing>
   Alternative: <the option you did not take>
   If wrong: <what undoing it costs and touches>
   ```

4. **Many rulings mean a weak card.** With more than two, the digest's first
   line says so: a weak card, for Prepare.

## Hard stops

The classes and "Ask once" are `build`'s (`hard-stops.md`). Here:

- **Look in the server first:** `engine updates` on the task and its plan. A `resolved` update deciding the same root cause covers
  you: cite its sequence in the PR body and carry on. An open plan question
  holds only new dispatches and its asker, not you; if it is your root cause, `engine ask <task>`, citing its sequence in the question and PR body.
- **Ask on your own task by default:** `engine ask <task> <lead> --why <text>`, then end
  your turn.
- **A plan question needs a proved-red default branch:** where
  `foreign-failures.md` still has you ask, ask it once with
  `engine ask <plan> <question>`. It holds your task and the plan's new
  dispatches; its resolution answers them all.
- **Host problems are the coordinator's readiness job, not a question.** A tool
  that breaks mid-task is `engine ask <task>`, never on the plan.
- **Never say the operator agreed without citing the update that holds it.**
  When the operator answers in the pane, the hook records it; do not re-post it.
- Only the operator ends the stop; resolving its last open question restores your task's state and wakes you.
