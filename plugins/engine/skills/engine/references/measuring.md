# Building and measuring in an initiative's session

You build, test or install only once the operator has said so in this session,
or the brief records that they did. If neither holds, ask first. Their word
covers what they named, not more. The gate of a documentation pull request is
not this: see [Documents](documents.md).

## Where

- **First run `engine host quiet <host>`,** before any build or test. While
  another holds the host, wait for the end it shows, or go elsewhere: new tasks
  stay away by themselves, you do not.
- **In a worktree made for it,** on the host you measure: use the repository's
  own command for one, else `git worktree add --detach`. Never in your reading
  worktree, and never in a task's.
- **Under the repository's own lock** for heavy work, when it has one, as its
  docs say.
- **Remove it afterwards,** with whatever you provisioned for it.
- What you build here is never committed or pushed. A change worth keeping is a
  plan's task.

## Quieting a host

Quiet a host first when other work on it would spoil the numbers: timings, load
or memory. Do not for a build or a test whose only answer is pass or fail, since
the hold keeps every other task off that host.

1. `engine host quiet <host> --for <duration> --why <text>`. No new session
   starts there until the end, at most 3 hours after the beginning. The operator
   is told. Refused because another holds the host, wait for that end or measure
   elsewhere.
2. The reply's `running` lists the tasks' and planners' sessions still there, and
   `kept` other initiatives' sessions, which stay open for good. All carry on, and
   are not yours to stop, move or read. Ask again with `engine host quiet <host>`
   every few minutes, and measure once `running` is empty and every session in
   `kept` is `waiting` or `limited`. Any other state may be work.
   While the reply has an `upgrade_hold`, an upgrade is setting the host up: wait.
3. Need longer? Repeat the first command: `--for` then counts from now, and the
   end never passes those 3 hours.
4. After the runs ask once more. Discard the readings if your hold is gone, as
   when the operator ended it, or began after the runs did.
5. `engine host quiet <host> --end` as soon as the runs are done, or when you
   give up. Never keep a hold for later.

Keep the numbers with `engine initiative measure add`, and say in the reading
whether the host was quiet.
