# Building and measuring in an initiative's session

You build, test or install only once the operator has said so in this session,
or the brief records that they did. If neither holds, ask first. Their word
covers what they named, not more.

## Where

- **In a worktree made for it,** on the host you measure: use the repository's
  own command for one, else `git worktree add --detach`. Never in your reading
  worktree, and never in a task's.
- **Under the repository's own lock** for heavy work, when it has one, as its
  docs say.
- **Remove it afterwards,** with whatever you provisioned for it.
- You still never commit, push or open a pull request. A change worth keeping
  is a plan's task.

## Quieting a host

Quiet a host first when other work on it would spoil the numbers: timings, load
or memory. Do not for a build or a test whose only answer is pass or fail, since
the hold keeps every other task off that host.

1. `engine host quiet <host> --for <duration> --why <text>`. No new session
   starts there until the end, at most 3 hours after the beginning. The operator
   is told. Refused because another holds the host, wait for that end or measure
   elsewhere.
2. The reply's `running` lists the sessions still there. They carry on, and are
   not yours to stop, move or read. Ask again with `engine host quiet <host>`
   every few minutes, and measure once the list is empty.
3. Need longer? Repeat the first command: `--for` then counts from now, and the
   end never passes those 3 hours. Discard a reading that ran past the end.
4. `engine host quiet <host> --end` as soon as the runs are done, or when you
   give up. Never keep a hold for later.

Keep the numbers with `engine initiative measure add`, and say in the reading
whether the host was quiet.
