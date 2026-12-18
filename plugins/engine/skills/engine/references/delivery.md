# Plan delivery

Read [the server rules](server.md) for updates, versioned writes, verdicts,
and hard stops. Read the plan's frozen `gates` and `integration` fields with
`engine plan show <plan>`, along with its body, overrides and updates.
Confirm the plan and repository agree on the effective gate and review
requirements before working. Keep the server's worktree and your private
task branch. Only the coordinator advances the shared integration branch.

## Planning

Use [the planner's breakdown](plan.md#breakdown). Give the sole terminal
task acceptance and delivery. Every other task must be its direct or
transitive prerequisite. Check the effective gate contract before plan
approval. Record any repository override needed for intermediate tasks.

## Task candidate

1. Build and test your change on the recorded plan tip. Make one clean
   commit whose sole parent is that tip. Apply the repository's testing
   rules, and use the plan's focused command plus changed tests and
   required checks for the impact. Run the full command for unknown
   impact, unsupported selectors, high-risk changes requiring full
   validation, or a missing focused command. Use the full command for
   any acceptance candidate.
2. Get independent review on the candidate relative to its plan tip.
   Post each verdict with `engine tell` and record the final validated
   head. Record the base, head, tree (`git rev-parse HEAD^{tree}`), scope,
   commands, results and start and end times. Push only your private
   branch. Intermediate tasks never open a PR, merge the default branch,
   or publish focused results as full-gate statuses.
3. Read the updates. If the task is `running`, set it `in-review` with
   `engine task state <task> --version <version> --state in-review`.
   Submit the passing evidence:

   ```text
   engine task integrate <task> --base <plan-tip> --head <head> --tree <tree> --scope <focused|full> --ran 'passed <command>' --started <RFC3339> --ended <RFC3339> --verdict APPROVED --evidence <review-and-gate-evidence> --request-key <key>
   ```

   Repeat `--ran` for each command. Reuse the key for an uncertain reply.
   On a stale-base rejection, read the current plan tip, follow the
   refresh procedure below, and submit with a fresh key. Once the server
   accepts the request, end the turn. The coordinator wakes the session
   with the next update.

## Integration updates

- **`integrate-turn`.** Preserve your prior work and rebuild as one commit
  on the new plan tip named in the update. Validate the combined impact
  of your changes and the incoming changes since your old base. Run
  `engine revalidate <reviewed-sha> <new-tip>` for a clean task refresh
  when its scope can satisfy the contract. Exit 3 asks for a fresh
  review, then the gate. Review conflicts and semantic changes afresh.
  Run any additional checks the contract and combined impact require.
  Record the actual scope, command, head and result with `engine tell`;
  push the refreshed candidate to your private branch and submit new
   evidence against the new tip. For an acceptance sync, use the sync
   procedure below to rebuild, review and fully gate it.
- **`integrate-refused` or `integrate-withdrawn`.** Read the reason and
  current state before repairing and requesting again.
- **`integrated`.** Report the commit with `engine tell`. For an
  intermediate task, tear down what you provisioned, leave the worktree
  and branch for delivery cleanup, run `engine task cleaned <task>`
  and end the turn. Acceptance continues through the final merge.

## Final acceptance

1. Run `engine task final-turn <task>` before expensive validation. If
   queued, end the turn and resume on the grant. Check its deadline and
   use `engine task final-extend <task> --body <reason>` before it expires
   if checks or review need longer.
2. Fetch the default branch and plan tip. If the tip needs to catch up,
   make a sync merge on your private branch with the recorded tip first
   and the current default-branch commit second. Review and fully gate
   it, then request integration with `--form sync`. Wait for the
   recorded integration before using it as the plan head. Integrate any
   acceptance changes through the task candidate procedure.
3. Check the full delivery diff against the current default branch and
   prove every plan objective. Obtain independent review of cross-task
   behaviour and new changes. Run the full gate once on the unchanged
   reviewed final candidate. If a run for integration already covered
   that exact head and full acceptance scope, carry its evidence into
   the final request. A changed candidate or base requires fresh full
   validation. On failure diagnose and repair, releasing the turn with
   `engine task final-release <task> --body <outcome>` and any gate
   evidence if delivery must wait.
4. Open or update the single PR from the shared plan branch to the
   default branch. Verify the recorded tip is the PR head and includes
   each integrated commit. If the task is already `in-review` with this
   PR URL, continue. To attach the URL after integrating in `in-review`,
   first set the task `running`; this keeps the finalisation turn.
   Set the running task `in-review` with `--pr <url>`, reading the task's
   current version before each state change.
   Check every named status is green on that head, including any status
   the repository requires a named contributor to publish. Submit
   `engine task merge-ready <task> --pr <url> --method <method>` with
   the evidence flags above, using `--scope full`, `--head <plan-tip>`
   and `--base <expected-default-branch-sha>`, with no `--form`.
   End the turn. The coordinator merges the pinned head.
5. On `merge-turn`, use the finalisation deadline and sync procedure,
   review and fully validate the new candidate before requesting again.
   On refusal, read the cause and reacquire the turn before validating
   again. On `merged`, follow the server cleanup turn and leave
   delivery-owned branches and worktrees to the coordinator.
