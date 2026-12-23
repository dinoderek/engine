# Plan delivery

Follow [the server rules](server.md). Read the frozen gates, integration
and overrides with `engine plan show <plan>`. Only the coordinator advances
the shared branch.

Follow [the review records workflow](../../build/references/review-records.md)
for every review. Submit dispositions and attest through the candidate head
before each `integrate` or final `merge-ready` request.

## Planning

Use [the breakdown](cards.md#breakdown). Give the sole terminal
task acceptance and delivery. Every other task must be its direct or
transitive prerequisite. Check the effective gate contract before plan
approval. Record any repository override needed for intermediate tasks.

## Task candidate

1. Build on the recorded plan tip. Make one clean commit whose sole
   parent is that tip. Run the focused command, changed tests and checks
   required by the repository. Run the full command for unknown impact,
   unsupported selectors, high-risk changes, a missing focused command
   or an acceptance candidate.
2. Get independent review on the candidate relative to its plan tip.
   Record the evidence the request below names; the tree is
   `git rev-parse HEAD^{tree}`. Push only your private branch.
   Intermediate tasks never open a PR, publish focused results as
   full-gate statuses, or merge the default branch except as below.
3. Read the updates. If the task is `running`, set it `in-review`.
   Intermediate tasks send any `review` ruling digest once, before
   requesting their own candidate. Submit the passing evidence:

   ```text
   engine task integrate <task> --base <plan-tip> --head <head> --tree <tree> --scope <focused|full> --ran 'passed <command>' --started <RFC3339> --ended <RFC3339> --verdict APPROVED --evidence <review-and-gate-evidence> --request-key <key>
   ```

   Repeat `--ran` for each command. On a stale-base rejection, follow
   `integrate-turn` below with a fresh key. Once accepted, end the turn
   and await a wake.

## Blocking sync

An intermediate task syncs only when something on the default branch blocks
it, never because that branch moved. On a conflict, or if the plan or card
pins its base, ask the operator.

1. Set your own work aside. Merge the default branch into the plan tip,
   tip first: Git's clean merge, no edits.
2. Run the registered full command. Have a fresh reviewer check the merge
   is exactly that.
3. Request integration with `--form sync --scope full`, that command
   verbatim in `--ran`, and `--evidence` naming the blocker and the commit
   fixing it.
4. On `integrated`, set the task `running` and carry on from the new tip.

## Integration updates

- **`integrate-turn`.** Preserve prior work. For a sync, repeat its
  procedure. For a task refresh, rebuild as one commit on the new plan tip
  and validate the combined impact since the old base. Run
  `engine revalidate <reviewed-sha> <new-tip>` for a clean task refresh
  when its scope can satisfy the contract. Exit 3 asks for a fresh
  review, then the gate. Review conflicts and semantic changes afresh.
  Report scope, head and result with `engine tell`, push and submit
  fresh evidence.
- **`integrate-refused` or `integrate-withdrawn`.** Read the reason before
  repairing and requesting again.
- **`integrated`.** Report it with `engine tell`. An intermediate
  task whose own candidate landed tears down what it provisioned, leaves
  worktree and branch, runs `engine task cleaned <task>` and ends the
  turn. Acceptance continues through the final merge.

## Final acceptance

1. Run `engine task final-turn <task>` before validation. If
   queued, end the turn and resume on the grant. Extend before the
   deadline with `engine task final-extend <task> --body <reason>`.
2. Fetch the default branch and plan tip. If the tip needs to catch up,
   make a sync merge on your private branch with the recorded tip first
   and the current default-branch commit second. Review it afresh. Use
   the focused command when the prior tip has recorded passing acceptance
   evidence, Git merged cleanly with no edits, and the selector covers
   the entire tip-to-sync diff. Set the comparison base to the prior tip
   and attest the focused command verbatim with `--ran`. Request integration
   with `--form sync --scope focused --refresh-base <default-branch-parent>`.
   Use the full command, without `--refresh-base`, if any condition is
   uncertain, the repo or task requires it, or the contract sets
   `full_refresh`. Wait for integration before using the new plan head.
   Integrate acceptance edits through the task candidate procedure.
3. Check the full delivery diff against the current default branch and
   prove every plan objective. Obtain independent review of cross-task
   behaviour and new changes. Reuse the full gate or the integrated
   focused sync's evidence at that head and base. Run the full gate for
   rebase delivery or when neither proof applies. Record the registered
   full command verbatim in gate evidence so later syncs can reuse it.
   On failure diagnose and repair, releasing the turn with
   `engine task final-release <task> --body <outcome>` and any gate
   evidence if delivery must wait.
4. Open or update the single PR from the shared plan branch to the
   default branch. Verify the recorded tip is the PR head and includes
   each integrated commit. Unless `in-review` with this PR URL,
   set the task `running`, keeping the turn, then `in-review` with
   `--pr <url>`. Check every named status is green on that head, including any a named
   contributor must publish. Send acceptance rulings, then submit
   `engine task merge-ready <task> --pr <url> --method <method>` with
   the evidence flags above, using the gate's actual scope,
   `--head <plan-tip>` and `--base <expected-default-branch-sha>`.
   For focused evidence reuse the sync's tree, commands and timestamps. Omit `--form` and `--refresh-base`.
   End the turn. Engine merges the pinned head.
5. On `merge-turn`, follow step 2 within the finalisation deadline, then
   request again. On refusal, read the cause and reacquire the turn before
   validating again. On `merged`, follow the server cleanup turn.
