# Failures you did not cause

Handle a failed gate yourself, on the default branch too. Ask only for the
cases under "Still ask". Never merge on a red gate, and never loosen a gate or
skip or weaken a test to get past one.

## Prove it

Look for an answer first: a fix on the default branch, which you merge in, or
an open repair for the same failure.

Then run the failing test or lane without your change, in a scratch checkout
of your base (`git worktree add --detach <scratch> <base>`, removed
afterwards). If it passes there, show from its output and your diff that your
change cannot reach it. Without that proof the failure is yours: fix it.

Put the commit, command, output and your choice below in the PR body. The
reviewer checks them.

## Act

| The failure | Do |
| --- | --- |
| Has a small fix in test code only | Fix it in your PR, in its own commit. In plan delivery, name it in the message of your one commit. |
| Needs a larger fix, or product code | Request a blocking repair, end your turn, and carry on from the repaired base when you are resumed. |
| Does not happen again without your change | Rerun the failed gate once. If it is green, request a repair that does not block, and carry on. If the same failure returns, it needs a fix: use a row above. |
| Is a host problem | Fix it and rerun, touching only processes and files you own. Otherwise it is the **Environment** hard stop. |

An engine server task requests a repair with `engine follow-up`, giving the
proof and a fingerprint naming the test. Where it is refused because repairs
are off or you are a repair yourself, ask instead of blocking, and report a
flake with `engine tell <task> --operator`. Outside the server, make the
repair a separate PR.

## Still ask

Ask under the closest class in `hard-stops.md` when:

- the fix would weaken an assertion or loosen a gate;
- it would change product behaviour or a contract, or touch security or data;
- a repair for the same failure was delivered or failed, and it is back.
