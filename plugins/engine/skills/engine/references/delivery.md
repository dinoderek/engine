# Plan delivery

Follow [server](server.md). Read gates, integration and overrides via
`engine plan show <plan>`. Only the coordinator advances the shared branch.
With no change to land, load [finishing](self-directed.md).
Follow [review records](../../build/references/review-records.md) every round. Submit dispositions and attest through the candidate head before each `integrate` or final `merge-ready` request.

## Planning

Follow [breakdown](cards.md#breakdown). The sole terminal task accepts and delivers.
Check effective gates before approval and record intermediate overrides.
[Any repository session](permissions.md) can switch via `engine plan preview`, then `engine plan delivery`.

## Task candidate

1. Commit once with the recorded tip as sole parent.
   Run focused gates, changed tests and repository checks. Run the full command for unknown impact,
   unsupported selectors, high-risk changes, a missing focused command
   or acceptance, except as "After a full pass" allows.
2. Get independent review against the plan tip.
   Record evidence including
   `git rev-parse HEAD^{tree}`. Push only your private branch.
   Intermediate tasks never open a PR, publish focused results as
   full-gate statuses, or merge the default branch except as below.
3. Read the updates. If the task is `running`, set it `in-review`.
   Intermediate tasks send any `review` ruling digest once, before
   requesting their own candidate. Submit the passing evidence:

   ```text
   engine task integrate <task> --base <plan-tip> --head <head> --tree <tree> --scope <docs|focused|full> --ran 'passed <command>' --started <RFC3339> --ended <RFC3339> --verdict APPROVED --evidence <review-and-gate-evidence> --result '<what-it-delivers>' --request-key <key>
   ```

   Repeat `--ran` for each command. On a stale-base rejection, follow
   `integrate-turn` with a fresh key. Once accepted, end the turn.

## After a full pass

Once the full command passed on the tip, or only steps like these followed
it, an acceptance edit or a clean sync (Git's merge, no edits) needs:

- **`--scope focused`:** the focused command, verbatim in `--ran`, with
  `TASK_BASE` set to the prior tip.
- **`--scope docs`,** if only Markdown changed: static checks, no tests.

A sync adds `--refresh-base <default-branch-parent>`. Run the full command,
without that flag, if the focused one cannot cover the diff, the repo, task,
`merge-turn`, `full_refresh` or the map's `full` or `exclusive` areas
(`behind_rule`) ask for it, or you are unsure.

## Blocking sync

An intermediate task syncs only when something on the default branch blocks
it, never because that branch moved. On a conflict, or if the plan or card
pins its base, ask the operator.

1. Set your work aside. Merge the default branch into the plan tip,
   tip first: Git's clean merge, no edits.
2. Run the registered full command, or less after a full pass. A fresh
   reviewer checks the merge is exactly that.
3. Request integration with `--form sync`, the scope run, that command
   verbatim in `--ran`, and `--evidence` naming the blocker and its fix.
4. On `integrated`, set the task `running` and carry on from the new tip.

## Integration updates

- **`integrate-turn`.** Preserve prior work. For a sync, repeat its
  procedure. For a task refresh, rebuild as one commit on the new tip
  and validate the combined impact since the old base. Run
  `engine revalidate <reviewed-sha> <new-tip>` for a clean task refresh
  when its scope can satisfy the contract. Exit 3 asks for a fresh
  review, then the gate. Review conflicts and semantic changes afresh.
  Report scope, head and result with `engine tell`, push and submit
  fresh evidence.
- **`integrate-refused` or `integrate-withdrawn`.** Read the reason, repair
  and request again.
- **`integrated`.** Report it with `engine tell`. An intermediate
  task whose own candidate landed tears down what it provisioned, leaves
  worktree and branch, runs `engine task cleaned <task>` and ends the
  turn. Acceptance continues through the final merge.

## Final acceptance

1. Run `engine task final-turn <task>` before validation. Only your host’s other merges wait.
   If queued, yield until granted. Extend with
   `engine task final-extend <task> --body <reason>`.
2. Fetch the default branch and plan tip. If behind, sync privately, in
   relaxed mode only on `merge-turn`: recorded tip first, default branch
   second. Review it afresh.
   Gate it, integrate it with `--form sync` and wait for it to land.
   Integrate acceptance edits as task candidates.
3. Check the full delivery diff against the default branch and prove every
   plan objective. Get independent review of cross-task and new behaviour.
   Reuse that head's evidence at that base. Run the full gate for rebase
   delivery or without any, naming the command verbatim in `--ran`.
   On failure repair, or to wait, release the turn with
   `engine task final-release <task> --body <outcome>` and gate evidence.
4. Open or update the single PR from the plan branch to the default
   branch. Verify its head is the recorded tip. Unless `in-review` with
   this PR URL, set the task `running`, keeping the turn, then
   `in-review` with `--pr <url>`. For pending checks run
   `engine task final-wait <task> --pr <url> --head <plan-tip>` and end
   the turn on success. On wake verify the turn and repeat from step 2.
   Require every named status green at that head, including contributors’.
   Send acceptance rulings, then
   submit `engine task merge-ready <task> --pr <url> --method <method>`
   with the evidence flags above at the gate's scope, `--head
   <plan-tip>` and `--base <expected-default-branch-sha>`. Below full
   scope, repeat the last evidence; `--base` is the last synced
   commit, if any. Omit `--form` and `--refresh-base`. End the turn.
5. On `merge-turn`, follow step 2 within the finalisation deadline, at the
   scope and base it names, then request again. Offering the tested head, in
   strict mode only, releases the turn: once approved, reacquire it for
   that head. On refusal, read the cause and reacquire the turn first. On `merged`,
   follow the server cleanup turn.
