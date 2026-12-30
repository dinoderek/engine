---
name: build
description: Build one task to a merged PR in any repo, outside the engine process. Use when the operator asks you to build, implement or ship one task, issue or change in this repo through review to a merged PR (gated unless the request or the repo says hands-off), or when you are spawned as a reviewer of another session's diff (`review`).
argument-hint: "[<task>] [gated | hands-off] | review"
---

# Build

Take one task through a green merge, using one session, worktree, branch and
PR. Use the request as the card when none exists. The repo supplies defaults.

## Modes

Use the kickoff's mode. If omitted, use the `AGENTS.md` (or `CLAUDE.md`)
default, or **gated** if unspecified.

| | Gated | Hands-off |
| --- | --- | --- |
| Open questions | Present each with your recommendation; wait for the answer | Decide each yourself |
| Hard stops | Ask in the session and wait (`references/hard-stops.md`) | The same |
| Merge | Say the PR is ready, with its head SHA, and wait for approval | Merge on green, without asking |

`review`: you are a reviewer, not a builder. Load `references/review.md` and
follow only it.

For plan delivery, the engine skill's
[delivery workflow](../engine/references/delivery.md) replaces the
task-PR, gate and refresh steps.

## Rules

1. **Start in the target repo.** First read `AGENTS.md` (or `CLAUDE.md`) and
   its always-load material.
2. **The repo's rules win.** Take commands, paths, gates, worktree verbs and
   the PR template from the repo. Only an override the operator agreed
   (`## Overrides` on the card) sets a repo rule aside. A repo rule that tells
   you to involve the operator is a hard stop unless an override covers it.
   Where the repo is silent, use `git worktree add` from the default branch,
   its standard test command and a concise PR body, and say so in the PR.
3. **Plans are never cited.** Code, tests and docs never mention an issue
   number, plan path or task ID. Commit messages and PR bodies may, except
   in an engine server task (the `engine` skill's "Plans are never cited").
4. **Durable decisions graduate** into the repo's owning doc, in the PR that
   ships them.
5. **GitHub is the host's `gh`,** with its configured sign-in and Git configuration.
6. **Never fake evidence.** A lane you did not run is not passed.
7. **Task and plan delivery.** With `Engine capture: after gate` in AGENTS.md, prefix
   every local gate (full, selected and `engine revalidate` included) with
   `sh <this skill directory>/capture.sh --full` (or `--focused`) from the worktree root. Never
   retry recording unflagged. For the contract load Engine's
   `docs/gate-records.md` (“After the gate”).

## Steps

1. **Open.** `engine version` must run: the plugin's merge guard calls it
   (**Environment** hard stop). Work only in a worktree from the remote's
   default branch, made with the repo's command. If your harness opened
   one, merge the default branch into it first. Commit work in progress;
   never use a bare `git stash`, which other sessions share.
2. **Load and check.** Read the card, its thread and the docs `AGENTS.md`
   directs you to. Check the card's assumptions against current default-branch
   code, docs and merged sibling work. Invalid assumptions are a **Drift** stop.
3. **Decide.** Settle the open questions for your mode (Decisions, below).
4. **Build.** Implement the outcome and card tests in the repo's assigned
   test layers. Update listed docs and other affected owning docs.
5. **Gates, cheapest first.** Stop at each failed stage. Use the repo's
   stage commands.
   - **Static** (seconds): format, lint, types, complexity, imports and the
     doc checks. Run them after every batch of edits and before every
     commit, and fix a failure before going on.
   - **Fast tests,** with coverage, on every code change (a docs-only
     diff skips them).
   - **Slow lanes** (infrastructure, simulator, browser) wait for review:
     run the ones the change and the card's **Gates** need once, on the
     approved diff, including lanes that run only locally.

   **Reruns are scoped** to what a change can break: a docs-only fix reruns
   static; a code fix reruns static, fast tests and the slow lanes whose
   paths it touched. Never rerun a lane only to read its failure: read its
   result file or log. For a failure you did not cause, on the default branch
   too, load `references/foreign-failures.md` and handle it without asking.
6. **Review.** Spawn a fresh reviewer that has not seen your work, in `review`
   mode, on the model and effort the kickoff names (`Reviewer model: <id>,
   effort <level>`) where the harness lets you choose them; otherwise it
   inherits yours. Give it the card and
   the branch diff against the remote default branch, with the repo's
   entrypoint as its checklist. Review only a diff green through fast tests.
   In server sessions, follow [the review records workflow](references/review-records.md) for every round.
   - Fix every real finding, rerun the gates the fixes touch, and review again
     with a new reviewer.
   - Decline a finding only with a reason; it goes in the PR body.
   - Repeat until `Verdict: APPROVED`. Stop only for a **Review** hard stop.
   - `Verdict: APPROVED` ends the review. Apply, defer or decline any of
     that round's `optional` findings, rerun the gates the edits touch, and
     go on: those edits keep the approval, so never review again for them or
     for the head they move. If those gates fail, revert the edit or get
     the fix reviewed alone. Nothing else inherits it, and an optional
     finding never justifies other work or sets a hard stop aside.
   - Record every round's verdict, and your answer to each finding, in the
     PR body. For the approved round add its reviewed head, each optional
     finding as implemented, deferred or declined (with a reason), that the
     later commits touch only those findings, and the final validated head.
     That head is the reviewed head from then on (steps 7 and 10).
   - Then run the slow lanes. A slow-lane fix gets a review of that fix
     alone.
7. **Refresh.** Fetch. If the default branch moved, merge it in and rerun
   static and fast tests, and the slow lanes whose paths the merge touched.
   A merge that resolved conflicts gets a review of the resolution alone; a
   clean merge needs none.
8. **PR.** Push and open the PR with the repo's template. Add the gate
   evidence (commands and results), any `low` notes, deviations from the
   card, declined findings, and truthful harness and model attribution.
   If printed, cite the `gate run` line in the gate evidence. Explain each
   drift flag in one sentence using load and overlap as evidence.
9. **CI.** Watch with `gh pr checks --watch`. On a failure, read the logs and
   the repo's result artifacts, fix, rerun what the fix can break (step 5),
   get a review of the fix alone, and push. A repo with no
   CI merges on the local gates alone.
10. **Merge.** Every change since the approved diff was reviewed (a clean
    merge of the default branch and the approved round's optional findings
    excepted), and the final head passed its gates.
    - Gated: say the PR is ready, with its URL and head SHA, and wait for the
      operator's explicit approval. If the head changes after that, ask again.
    - Hands-off: merge on green.
    - Merge with `gh pr merge <n> -R <owner/repo> --<method>
      --match-head-commit <sha>` (the repo's merge method). Run any base or
      head check as its own command first: an allow rule matches a command by
      its prefix.
    - Never enable auto-merge or use `--admin`. The merge guard blocks both,
      any merge without `--match-head-commit`, and API merges.
11. **Clean up.** Report what shipped and every deviation. Run the repo's
    worktree-release command from outside the worktree and say what it
    removed. If the PR closed unmerged, a gated run asks before releasing.

Read and act on operator messages and overturned decisions before each step. For otherwise equivalent choices recommend the simpler one with less test time.

**Unattended sessions.** With `ENGINE_UNATTENDED=1` in your environment,
nobody watches your screen. A denied permission request with no route that
needs no new permission is the **Permission** hard stop: raise it with the
exact tool, input and rule, a denied merge too.

## Decisions

You decide, without asking:

- internal design, naming and structure;
- which test layer a claim belongs in;
- the card's **Open** questions (gated: after presenting them), and choices
  its design left open;
- refactors inside the modules the task touches;
- UI details within the agreed mocks;
- adding dev-only dependencies.

None of these is a ruling or needs a note. Renaming a helper, testing a
parser in a unit test, splitting a function to meet a lint target, or
picking one of the card's Open options: a reviewer judges each in the diff.

**`low` notes are optional.** At most five one-line notes in the PR body,
in the template's rulings section if it has one (in its format), else under
a collapsed `<details><summary>Low-risk decisions</summary>`, and only for
something a reviewer would otherwise ask about, or the repo asks to log. No notes is the normal case.
Anything bigger than a note is either a hard stop or, in an engine
server task, a `review` ruling (the `engine` skill).
