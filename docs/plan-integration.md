# Plan integration

> **Owns:** a plan-delivery task's integration request, its evidence, the plan's integration queue and the coordinator's records of it, where the plan's tasks start, how a refreshed candidate is revalidated, and what an integrated task satisfies. **Not here:** delivery modes, the gate contract, the acceptance rule, the integration branch and its host ops (`plan-delivery.md`), the merge queue (`coordinator.md`).

## Requests

A task of a plan in plan delivery puts its reviewed commit on the plan's
branch through the plan's integration queue; an integration request carries
no PR.

`engine task integrate <task> --base <sha> --head <sha> --tree <sha> --scope
focused|full [--form task|sync] --ran '<passed|failed> <command>'...
--started <time> --ended <time> --verdict APPROVED --evidence <text>` comes
from the task's own execution, with the task `in-review` and no open
question, and its plan `planned` and running. It is refused when:

- the base is not the plan's recorded tip, or the head is the base;
- a run failed or has no result, no command ran, the times are missing or
  reversed, or the verdict is not `APPROVED`;
- the scope is narrower than `control.RequiredScope`: `full` for the
  acceptance task and for a contract with no focused command;
- the form is `sync` from any task but the acceptance task.

An unchanged repeat returns the request it repeats.

## Evidence

A request's evidence is stored on its update, never rewritten, with source
`worker`: what the executor attests, including when its gate started and
ended. A head gated again gets another entry. Recording an integration adds
a `machine` entry, the base and head the host verified. `control.EvidenceOf`
lists a head's entries.

## The queue

A request joins its plan's integration queue: the merge queue's records and
phases, keyed by plan, so a plan's integrations go one at a time while other
queues carry on. `engine merge-queue <plan>` shows it. Leaving `in-review`
for anything but a hard stop withdraws it (`integrate-withdrawn`).

The coordinator records each host outcome in process
(`internal/control/integrate_record.go`); no API operation reaches these:

| Record | Effect |
| --- | --- |
| `RecordBranch` | a new branch's base and tip; the same again ends a missing branch's hold |
| `RecordIntegrated` | only from the expected tip, which must be the recorded tip and the request's base: the tip moves to the head, the task, unless it is the acceptance task, is `done` with its integration record, and the queue's other entries get an `integrate-turn` naming the new tip |
| `RecordIntegrateTurn` | a `stale` reply: an `integrate-turn` |
| `RecordIntegrateRefused` | ends the entry with `integrate-refused` and the reason |
| `RecordBranchMissing` | holds the plan's integrations and tells the operator once |

The same integration again is a no-op; one whose request left the queue
meanwhile is still recorded, telling the operator. Each update on the task
wakes its executor.

## A task's start

`control-spawn` takes a plan branch and its integrated tip (`base_branch`,
`base_tip`) for the coordinator's dispatch to supply. A new task branch
starts at that tip, which must be on `origin`'s plan branch after the
clone's fetch: a missing branch or tip, or a tip off the branch, refuses the
spawn with its cause and claims nothing. A resumed or moved task keeps its
recorded branch, as in task delivery; one never pushed resumes while
`origin` has all its commits, the plan tip's included. A host whose engine predates task bases refuses them,
and is told to run `engine setup --host <name>`.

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

An integrated task is `done` with its integration record: commit, base and
request. Its plan is delivered only when its verified delivery
(`plan-delivery.md`) sets it `done`, never the all-tasks-done path. Setting
such a task or plan `done` otherwise, and `complete-external`, are 409s.

Every reader of a dependency or wait uses `control.Satisfies`: an integrated
task unblocks its own plan's tasks, while another plan's task depending on
it, and an `--after` wait on it or its plan, wait for delivery. A consumer
outside the plan of any of its tasks thus waits on the whole plan, and the
cycle checks of task create and edit, `run --after`, a change to plan
delivery count that wait, as does `engine lint` among the plan view's items.
`plan-view` adds the plan of an integrated dependency the caller can read.
