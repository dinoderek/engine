# Failures you did not cause

Handle a failed gate yourself, on the default branch too. Ask only for the
cases under "Still ask". Never merge on a red gate, and never loosen a gate or
skip or weaken a test to get past one.

## Prove it

First look for a fix on the default branch. If there is one, take it (below).

Then run the failing test or lane without your change, in a scratch checkout
(`git worktree add --detach <scratch> <commit>`, removed afterwards) of your
base and, where it differs, of the default branch's head. A failure that
happens on neither is foreign only if its output and your diff show that your
change cannot reach it. Passing on a
rerun, or alone, proves nothing. Without proof the failure is yours: fix it.

Give the reviewer the commit, command, output and your choice below, and put
them in the PR body, or in `engine tell` and `--evidence` where the task has
no PR. If the failure comes after approval, get the proof reviewed alone
before you merge or integrate.

## Act

| The failure | Do |
| --- | --- |
| Has a small fix in test code only | Fix it in your PR, in its own commit. In plan delivery, name it in the message of your one commit. |
| Needs a larger fix, or product code | Request a repair and wait for it. |
| Is only on the plan tip | Fix it in your candidate, whatever its size: a repair starts from the default branch, which does not have it. |
| Is foreign but does not happen without your change | Rerun the failed gate once in the whole task. Green: request a repair, do not wait, and carry on. The same failure again is yours unless you now reproduce it without your change. |
| Is a host problem | Name the fault, fix it and rerun once, touching only processes and files your session started or created. If you cannot name it, or it fails again, treat it as the row above. If you cannot fix it, it is the **Environment** hard stop. |

**Take a fix** by merging the default branch. In plan delivery use the delivery
workflow's "Blocking sync", or for the acceptance task "Final acceptance".

**Request a repair** in an engine server task with `engine follow-up`, without
`--blocking`. Its card holds the proof. Its fingerprint is `<file path>:<test>`,
or the lane without a test, so other tasks reuse the same repair: at most 128
letters, digits or `._:/-`, a letter or digit first, any other character as
`-`. Read the repair it returns with `engine task show`. To wait, unless that
repair has `failed`, commit and push, run `engine task wait <task> --after
<repair> --version <n>` and end your turn; if it is already delivered, take the
fix and carry on. Outside the server, make the repair a separate PR.

## Still ask

Ask under the closest class in `hard-stops.md`, else **Gates**, when:

- the fix would weaken an assertion or loosen a gate;
- it would change product behaviour or a contract, or touch security or data;
- its repair has `failed`, or your base already holds a fix and it is back;
- you must wait for a repair and `engine follow-up` is refused, because
  repairs are off or you are one. For a flake, report it with `engine tell
  <task> --operator` instead and carry on.
