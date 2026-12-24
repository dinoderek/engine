# Merging behind the base

> **Owns:** when a head that is behind its base merges untested on it, the operator's map and table, what a refresh must test, and `engine revalidate` for a PR. **Not here:** the queue, the operator's approval and turn windows (`merge-queue.md`), a plan's final PR (`plan-finalisation.md`), a plan task's candidate (`plan-integration.md`).

## Modes

Strict is the default: a behind head merges only on the operator's approval.
Only the operator sets `engine repo behind <repo> relaxed [--rule-file <toml>]
--version <n>`, or `strict`. Relaxed needs a gate contract naming a PR check;
removing all named checks restores strict. The server keeps the map and
records changes. In relaxed mode the table decides alike for a task's PR and
a plan's final PR, however far behind, and a session cannot offer the tested
head to the operator (`offerMerge`), who can still approve one.

## The map

The map lists only exceptions. With no file there are none, and every clean,
green head merges. Every field is optional:

```toml
leaf = ["docs", "tests"]
shareable = ["docs"]
exclusive = ["migrations"]
full = ["build"]
unlisted = "ordinary"
commit_limit = 0
[paths]
"src/" = ["api", "ui"]
"src/docs/" = ["docs"]
"test/" = ["tests"]
"db/" = ["migrations"]
"go.mod" = ["build"]
```

The longest literal prefix wins. `leaf` areas are ones nothing depends on;
`shareable` ones may change on both sides, even in one file; `exclusive`
ones never on both; `full` ones, dependencies and build configuration, on
neither. An area is not both `leaf` or `shareable` and `exclusive` or
`full`.

- **`unlisted`** is what a path no prefix matches is: `ordinary`, the
  default, which both sides may change, or `refuse`, which needs the full
  command.
- **`commit_limit`** is how many commits behind a head may merge. The
  default, 0, is no limit.

**A stored map without `unlisted`** predates the field and keeps its meaning:
it refuses an unlisted path, more than ten commits and 300 files or more on a
side, a rename counting as two. Naming no `full` area either, it decides only whether a task's behind
head merges: its turns name no scope, and a plan's final PR keeps the strict
checks. `engine repo show <repo>` shows the map. To replace it, set `relaxed`
again: with no file, or with a file of the exceptions worth keeping, which
the server stores as `ordinary` unless it says `refuse`.

## The table

The host reads both sides' changed files with Git in its clone, from the one
commit the head and the base share, counting both names of a rename
(`internal/hostops/changed_paths.go`). The first row that holds decides
(`internal/hostops/merge_rule.go`):

| Case | Result |
| --- | --- |
| a conflict, a moved head, changes Git cannot read, an unreadable comparison, an uncertain merge state, a named check without outright success, a path or count the map refuses | refresh, full |
| either side touches a `full` area | refresh, full |
| both sides touch one `exclusive` area | refresh, full |
| a shared file with an area that is not `shareable` | refresh, focused |
| a shared area that is not `shareable`, neither side being only leaves | refresh, focused |
| anything else | merge as it is |

GitHub's own rules come first: where it requires an up-to-date branch, a head
the table would merge refreshes, focused. A contract with `full_refresh`, or
a plan's rebase delivery, makes every refresh full.

## The refresh

The `merge-turn` update carries `refresh` (`scope`, `reason` and, when
focused, the `base` judged), and its text gives the command to run
(`internal/reconcile/refresh.go`):

`engine revalidate --scope focused --base <sha> --focused <command> --full
<command> <reviewed-sha> <pr-url>`, or `--scope full --full <command>`.

- **Focused** takes in exactly the base judged, since later commits were
  not. It runs only on Git's merge of the open PR's head and that base, with
  no edits; anything else runs the full command.
- **The focused command** is the contract's, run by `sh` with `TASK_BASE` set
  to the previously tested head, so it covers what came in. `<paths>` in it
  becomes both sides' paths; another placeholder means the full command.
- **Cannot cover the change:** the command prints a line starting `engine:
  full gate required`, and the full command runs. Any other failure fails
  the refresh.
- **The worktree** must be clean at one HEAD before and after.

**Without a scope,** `engine revalidate <reviewed-sha> <pr-url>` makes the
same checks and runs the full dev or Make gate, unless the repository opts
into a scoped refresh (`project-context.md`). A stricter card wins.

**Sophia OS** narrows a gate only for a named contributor off the fleet gate
box, from a head with three green statuses. Without a scope, only
documentation Markdown and backend or frontend source paths qualify: incoming
docs use the reviewed head as baseline, PR docs the new base with green local
gate evidence, others the common ancestor. That path policy never widens a
named scope. Engine posts no statuses and still checks every new head.

## What is recorded

The `merged` update names the head, the base commit judged, how many commits
behind it was and the approval or rule version, in its text and its `behind`
field. The base can still move between the check and the merge, so the host
compares the merge commit's first parent with the base it judged and reports
a difference; a plan's head current with that base may so land zero commits
behind it. A rebase merge cannot show this, and says so. After a lost
reply, the first parent is read back under the saved permission and stands
for the base judged; an open PR needs fresh authority.

A host too old for a permission refuses its argument, which is never read as
a merge. Run `engine setup --host <name>`.

No post-merge gate runs. Repair plans list such merges for 48 hours with the
strict command.
