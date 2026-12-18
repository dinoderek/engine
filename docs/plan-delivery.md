# Plan delivery

> **Owns:** delivering a plan through one integration branch: the host ops that create and advance it, their contract, where its tasks start, how a refreshed candidate is revalidated, and how its final PR is bound. **Not here:** how the coordinator reaches a host and the envelope every op replies in (`coordinator.md`).

## Integration branch ops

Only the coordinator advances a plan's integration branch, through two host
ops (`internal/hostops`), run in process or over SSH (`internal/remote`)
with the same replies. Each op works in engine's control clone of the repo,
under the clone's lock, and reads the branch on `origin` afresh before
acting. No push ever forces past another tip: each carries a lease from the
tip the op expects, or from no branch at all.

- **Outcomes.** Every decided outcome is a reply `code`, with the branch's
  `tip` when it has one and a `reason`, and exits 0. A malformed request is
  a refusal. A git failure the op cannot read back is an error: the outcome
  is unknown, never a verdict.
- **Fields.** Requests name `branch`, `expected_tip`, `head`, `form` and
  `base`. `--remote` is where a first clone comes from, as for `ready`.
- **Older hosts.** A host whose engine predates an op is told, as one on
  another protocol is, to run `engine setup --host <name>`.
- **The default branch** is never a plan's branch: both ops refuse it.

### `plan-branch --repo <r> --branch <b> [--base <sha>]`

With a base, it creates the branch at that commit, which must be on
`origin`'s default branch after a fetch. Without one, it reads the tip.

| Code | When |
| --- | --- |
| `created` | `origin` had no such branch; it is now at the base |
| `already-created` | the branch is already at the base: an interrupted creation, so it is the plan's |
| `collision` | the branch is at another commit; it is never adopted |
| `base-outside-default` | the base is not on the default branch |
| `present`, `missing` | read: the branch's tip, or no branch |

### `integrate --branch <b> --expected-tip <sha> --head <sha> --form task|sync`

It first reads the branch: already at the head is `already-integrated` (a
push whose reply was lost), absent is `missing-branch`, and at any tip but
the expected one is `stale`. At the expected tip, it fetches the head from
`origin` by its commit, so any host can integrate a pushed task branch, and
checks the candidate's shape:

- **task:** one commit whose sole parent is the expected tip;
- **sync:** a merge whose first parent is the expected tip and whose second
  is on the default branch.

Any other shape, a head that is not a commit, or one neither `origin` nor
the clone has, is `invalid-candidate`; a head only the clone has, such as an
unpushed commit of a worktree on that host, is pushed with the branch.
Otherwise it pushes, and replies `integrated`. A failed push is settled by
reading the branch again: at the head it is `integrated`, elsewhere `stale`
or `missing-branch`, and still at the expected tip the outcome is unknown.

## A task's start

`control-spawn` takes a plan branch and its integrated tip (`base_branch`,
`base_tip`) for the coordinator's dispatch to supply. A new task branch
starts at that tip, which must be on `origin`'s plan branch after the clone's fetch: a
missing branch or tip, or a tip off the branch, refuses the spawn with its
cause and claims nothing. A resumed or moved task keeps its recorded branch,
as in task delivery. A host whose engine predates task bases refuses them,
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

## The final PR

`merge` takes a plan's final-PR binding (`--plan-branch`, `--plan-tip`, one
`--check` per name in the plan's gate contract) for the coordinator to
supply; a task's PR has none and merges as before. Before the task-mode
verdicts, the host refuses:

| Code | When |
| --- | --- |
| `wrong-source` | the PR's head is not the plan branch in the same repository |
| `wrong-base` | it targets anything but the default branch |
| `merged-outside` | it merged at a head other than the tip: never delivered; the operator is told |
| `omitted-commits` | its head lacks the recorded tip |
| `head-moved` | its head holds the tip and more |
| `missing-check`, `red` | a named check has no run on the head, or its newest did not succeed |

The request's head must be the recorded tip. No checks at all, or a skipped
or neutral named check, is not green, and a missing named check waits only while other checks run. Then, as for a
task, the PR must be green, mergeable, unblocked and not behind its base.
