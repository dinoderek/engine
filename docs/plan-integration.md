# Plan integration

> **Owns:** a plan-delivery task's integration request, its evidence, the plan's integration queue, the coordinator's pass over it and its records, where the plan's tasks start, how a refreshed candidate is revalidated, and what an integrated task satisfies. **Not here:** delivery modes, the gate contract, the acceptance rule, the integration branch and its host ops (`plan-delivery.md`), the merge queue (`merge-queue.md`), the final merge and delivery (`plan-finalisation.md`).

## Requests

A task of a plan in plan delivery puts its reviewed commit on the plan's
branch through the plan's integration queue; an integration request carries
no PR.

`engine task integrate <task> --base <sha> --head <sha> --tree <sha> --scope
docs|focused|full [--form task|sync] [--refresh-base <sha>] --ran '<passed|failed> <command>'...
--started <time> --ended <time> --verdict APPROVED --evidence <text>` comes
from the task's own execution, with the task `in-review` and no open
question, and its plan `planned` and running. It is refused when:

- the base is not the plan's recorded tip, or the head is the base;
- a run failed or has no result, no command ran, the times are missing or
  reversed, or the verdict is not `APPROVED`;
- the scope is narrower than the contract, or the chain below, allows;
- a full sync by a task other than the acceptance task lacks the registered
  full command among its runs.

An unchanged repeat returns the request it repeats.

### Less than the full gate

A task's own candidate needs the focused gate, and the acceptance task's, or
any sync, the full one. After a recorded full pass on the tip, two steps need
only what they can break: an acceptance edit, and a **clean sync**, whose
only change is Git's merge of the default branch.

- **`--scope focused`** runs the registered focused command, verbatim in
  `--ran`, with `TASK_BASE` set to the tip. If it cannot cover the change,
  the full command runs.
- **`--scope docs`** is for a candidate that changes only Markdown. It needs
  the repository's static checks, and no test command.
- **A sync** adds `--form sync --refresh-base <default-branch-parent>`.

A step that landed is a tested tip for the next, so steps form a chain, each
naming the head it was built on. The server reads it back to a full pass at
every step and at the final request (`internal/control/acceptance_refresh.go`):
a gap, a recorded failure since or another command breaks it. Acceptance
counts only its own evidence; another task's sync, every task's full passes
and steps. A task's own focused candidate is neither: after one lands, the
next blocking sync needs the full gate.

The full command stays for a conflict, a contract that sets `full_refresh`, a
stricter repo or task rule, an area the relaxed map keeps `full`, or
`exclusive` when both sides touch it, and a `merge-turn` that names the scope `full`; one
that names `focused` gives the base to merge and the command (`merge-behind.md`).

The server stores such a step as the form `acceptance-edit` or
`acceptance-refresh`, and its host proves the claim before advancing the
branch: the parents, both recorded trees, Git's own merge for a sync, and for
`docs` that nothing but Markdown differs. After an interrupted push, a
read-only host call repeats these checks before Engine records it. A host too
old for them refuses the request: run `engine setup`, or the full gate.

## Evidence

A request's evidence is stored on its update, never rewritten, with source
`worker`: what the executor attests, including when its gate started and
ended. A head gated again gets another entry. Recording an integration adds
a `machine` entry, the base and head the host verified. `control.EvidenceOf`
lists a head's entries.

## The queue

A request joins its plan's integration queue: the merge queue's records and
phases, keyed by plan, so a plan's integrations go one at a time while other
queues carry on. `engine merge-queue <plan>` shows it; an entry naming a
`plan` is an integration. Leaving `in-review` for anything but a hard stop
withdraws it (`integrate-withdrawn`).

The coordinator records each host outcome in process
(`internal/control/integrate_record.go`); no API operation reaches these:

| Record | Effect |
| --- | --- |
| `RecordBranchCall`, `ClearBranchCall` | the call the coordinator is about to make on the branch, cleared with its outcome |
| `RecordBranch` | a new branch's base and tip; the same again ends a missing or moved branch's hold |
| `RecordIntegrated` | only from the expected tip, which must be the recorded tip and the request's base: the tip moves to the head, the task is `done` with its integration record, and the queue's other entries get an `integrate-turn` naming the new tip. The acceptance task, and any task whose request is a sync, stays open with no integration record |
| `RecordIntegrateTurn` | an entry built on an older tip: an `integrate-turn` |
| `RecordIntegrateRefused` | ends the entry with `integrate-refused` and the reason |
| `RecordBranchMissing`, `RecordBranchMoved` | holds the plan's integrations: the branch is gone, or at a tip engine did not put it at; tells the operator once per tip |

The same integration again is a no-op; one whose request left the queue
meanwhile is still recorded, telling the operator. Each update on the task
wakes its executor.

## The coordinator's pass

After the merge queues, each pass runs the integration of every coordinated
plan in plan delivery once it is `planned` (`internal/controlrun/integrate.go`).
Each step is decided on a fresh read (`reconcile.DecideIntegration`):

1. **A recorded call first.** The coordinator records each creation and
   integrate call before making it, so a reply lost to a failure or a
   restart is settled before anything else is admitted. A creation is made
   again. An integration is settled by reading the branch: at the call's
   head it was integrated, at its expected tip the call is cleared, and
   anywhere else, or gone, holds the plan. A failed call is unknown, never
   retried blindly.
2. **A branch not yet created, or held,** is read each pass. Found at its
   recorded tip, a hold ends; creation is in `plan-delivery.md`.
3. **One integrate call** per plan and pass, from the recorded tip, for the
   first waiting entry whose task is `in-review` with no open question. It
   runs on the task's current host, a moved task's new one, which fetches
   the candidate from `origin`.

| Reply | Recorded |
| --- | --- |
| `integrated`, `already-integrated` | `RecordIntegrated` |
| `invalid-candidate` | `RecordIntegrateRefused` |
| `missing-branch` | `RecordBranchMissing` |
| `stale`: the branch moved without engine | `RecordBranchMoved` |
| a refusal, an older host's included | the call is cleared, made again next pass; the operator is told once per reason |
| an unreachable host | the call stays recorded; the host's question tells the operator |
| any other failure, or an unknown reply | the call stays recorded, and counts on the entry |

To end a hold, put the branch back at its recorded tip. An entry whose calls
failed `reconcile.GhFailures` times, each leaving the branch where it was,
is refused, telling the operator, as is one whose task's host left
`hosts.toml`; a new request, or a call the host answers, counts afresh.
Branch ops failing with no known outcome for `reconcile.HostWait` tell the
operator once, until one answers.

An executor waiting idle on its integration is parked as one waiting on a
merge is, unless it holds the finalisation turn: an `integrate-turn`, or
its sync landing, wakes it only into a free slot, the turn's holder first. A landed sync leaves its session, worktree and branch in use. An
integrated task gets a merged task's cleanup turn and release, except that its session
is released, pushing nothing and keeping its worktree and branch until the
plan's delivery releases them.

## A task's start

The coordinator's dispatch of a plan's task passes `control-spawn` the plan
branch and its recorded tip (`base_branch`, `base_tip`), and starts none
while the branch is uncreated, missing or moved (`plan-delivery.md`). A new
task branch starts at that tip, which must be on `origin`'s plan branch
after the clone's fetch: a missing branch or tip, or a tip off the branch,
refuses the spawn with its cause and claims nothing. A resumed or moved task
keeps its recorded branch, as in task delivery; one never pushed resumes
while `origin` has all its commits, the plan tip's included. A host whose
engine predates task bases refuses them for its own setup: the dispatch ends
refused, naming `engine setup --host <name>`.

## Refreshing a candidate

When a sibling lands first, the executor makes its candidate again as one
commit on the new tip, then runs `engine revalidate <reviewed-sha>
<plan-tip>` at a clean root. The candidate keeps its review only when the
reviewed commit sits on a base the new tip holds, Git's automatic merge of
its change onto the tip (`git merge-tree --merge-base`) has no conflict,
the candidate's tree is that merge byte for byte, and the tip's `AGENTS.md`
holds `Engine refresh: retain review`. Otherwise it exits 3, runs no gate
and names why: the candidate needs a fresh review, then the gate. A
failing gate never exits 3.

A kept review runs the repository's focused gate where its scoped-refresh
line allows both sides' paths, else the full gate, and says which it
passed: a focused pass is never reported as full.

## Integrated and delivered

For the review audit recorded after delivery, load `review-records.md`.

An integrated task is `done` with its integration record: commit, base and
request. One that only landed a sync is not integrated: its own later
candidate completes it. Its plan is delivered only when its verified delivery
(`plan-finalisation.md`) sets it `done`, never the all-tasks-done path. The one
exception has nothing to deliver: with no integration, and every task dropped
or done, at least one of them finished without a change, the coordinator sets
the plan `done` with no pull request, then deletes its unused branch from
`origin`, kept if someone else moved it. A plan reopened then has it created
again, and a reopened integrated task that finishes stays integrated. A finish is refused to the acceptance
task, or the plan's last open task, once the branch holds integrated work. Setting
such a task or plan `done` otherwise, and `complete-external`, are 409s, but for
the operator's override (`changing-work.md`).

Every reader of a dependency or wait uses `control.Satisfies`: a task finished
without a change satisfies all of them, and an integrated
task unblocks its own plan's tasks, while another plan's task depending on
it, and an `--after` wait on it or its plan, wait for delivery. A consumer
outside the plan of any of its tasks thus waits on the whole plan, and the
cycle checks of task create, edit and wait, `run --after`, a change to plan
delivery count that wait, as does `engine lint` among the plan view's items.
`plan-view` adds the plan of an integrated dependency the caller can read.
When an open task moves, the source plan retains links to its landed
steps for ancestry and deletion checks. Its gate evidence cannot qualify the destination.
A pending move blocks new pushes and waits for recorded calls to settle,
even on a stopped plan or held branch.
A new dependency or wait on a dropped item, or on a task integrated into a
dropped plan, is refused: reopen it first. A task may be integrated while its
plan has no single final task: only the final request needs one
(`plan-delivery.md`, "Acceptance rule").
