# Plan delivery

> **Owns:** delivering a plan through one integration branch: the host ops that create and advance it, and their contract. **Not here:** how the coordinator reaches a host and the envelope every op replies in (`coordinator.md`).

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
