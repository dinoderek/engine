# Engine · What changed in 2026

<!--
> **Owns:** Engine’s 2026 decisions. **Not here:** current operating instructions (`operator-setup.md`).
-->

On 24 October, Engine’s first feature run produced seven merged pull requests for BoGa’s muscle groups feature. Three sessions could run at once on one Mac. One of them spent 78 minutes waiting for permission to read a file before it even claimed its task.

The [run report](https://github.com/dinoderek/engine/commit/d044a9cffafd84686f60a914e560452be17d89e8) shows why starting coding agents was only part of the job. Engine also needed to track work that hadn’t started, decide when a change could merge and recover when a session stopped responding.

## Running tasks across machines

### 19–22 October · Give each task its own session

We made [claiming a task](https://github.com/dinoderek/engine/commit/36d5bc495f4f9bcd9e8a7b2ef1eec644791548d2) the responsibility of the agent doing the work. The [first launcher](https://github.com/dinoderek/engine/commit/f002978ca5602b76bb4a4bf3474d4dc5a846f6e3) started one Claude Code session per task. Each had a Git worktree and a tmux window, so an operator could inspect one task without interrupting the others.

### 24–25 October · Put scheduling in code

During the BoGa run, a Claude Code session repeatedly checked progress and launched the next task. We added [permission logging](https://github.com/dinoderek/engine/commit/e6ac78aa90c3aa58343a1245fdd6f581b75db6fd) and [a preflight check](https://github.com/dinoderek/engine/commit/6e7b37edbbf7be328dce8beac6675b14ddf0ef9e), then moved scheduling into [a Go coordinator](https://github.com/dinoderek/engine/commit/63e1266597e16df7a3b4aa7fd2861633623682a7). It could compare ready tasks with available capacity, flag sessions that had started without claiming work and release finished sessions. The coordinator makes those decisions without a model call.

### 25–26 October · Choose the machine and coding agent separately

Engine gained [placement across hosts](https://github.com/dinoderek/engine/commit/8e421d9f22e3c71e98cdab0889350fbc72265957) and ran [Codex on two machines](https://github.com/dinoderek/engine/commit/c0cd1ca82101a1fd3cb0acd1c894efaf3812e33b). On 9 November, we put Claude Code and Codex behind a [common adapter interface](https://github.com/dinoderek/engine/commit/87d26195de594dd96e6389648af0132defcaa01e). Each adapter handles the details of launching and observing its sessions. The scheduler can use the same rules for capacity, required tools and availability across both.

## Coordinating work and decisions

### 7–9 November · Give plans a permanent home

We moved plans, tasks, execution attempts and operator questions to a [private control server](https://github.com/dinoderek/engine/commit/d9c68f178607483010136d4f4cdf3bcc212f596b). GitHub kept the code, pull requests and CI results. The [coordinator](https://github.com/dinoderek/engine/commit/90fe63b8ba52dfdbb5fd74ef182d71cf054f499b) can rebuild its view from server records and live sessions after a restart. On 23 November, we moved storage to [in-process SQLite](https://github.com/dinoderek/engine/commit/e2fce0da104be13e1da905c0b3fc255a2b02a510) with [indexed reads for each plan](https://github.com/dinoderek/engine/commit/dc2c70802cab0d94b75264cd1ebc207931c7f479).

### 9 November · Put the coordinator in charge of merges

We replaced the repository merge lock with [a queue for each repository](https://github.com/dinoderek/engine/commit/3a84d0d705b354967c3b5f0979733d3082ed7c77). An agent submits the commit it reviewed and tested. If the branch needs refreshing, the agent updates it and submits the new commit for validation. On 18 December, we let [ready changes go first](https://github.com/dinoderek/engine/commit/606583bd058122324f184cd0d881a8ffe56f1f7f) while other branches refresh or wait for GitHub checks.

### 21 November · Let the operator answer from a phone

The [first dashboard](https://github.com/dinoderek/engine/commit/8ce90acbd5935f0e90b87c11c04090eb54a39200) showed progress. We added [plan and task controls](https://github.com/dinoderek/engine/commit/9f663ef468599e9e5228b9c050503ce690d10844) and [Telegram alerts with one-tap replies](https://github.com/dinoderek/engine/commit/f915510cb4f962ebf7ee86f2a980106cf20a6789). A question that stops a task can now reach the operator without an open terminal. We [tested the phone workflow](https://github.com/dinoderek/engine/commit/af684e5e27520724d2e9a37f7771902ff38453f2) with a phone-sized browser window and a simulated Telegram service.

## Delivery and recovery

### 18–19 December · Allow one pull request for a whole plan

The first BoGa run used one pull request per task. With [plan delivery](https://github.com/dinoderek/engine/commit/bb36987214f315dd477703ce4482e3dbe151c99a), reviewed tasks can now [build on a shared integration branch](https://github.com/dinoderek/engine/commit/1642f5c4ccc2b28f0e44b1360cdeccd3ffaf72e8). A final acceptance task checks the combined result and requests [one merge](https://github.com/dinoderek/engine/commit/2af4955085d2377f83e83be44a846f00b9c9d6bd). Repositories can still choose a separate pull request per task. An [end-to-end test](https://github.com/dinoderek/engine/commit/2e15d7d3cc4114e436f4635aad51cfe5c0183fba) covered the integration path using real Git repositories.

### 19 December · Set limits on automatic recovery

A quiet session might be working, waiting for input or stuck. Engine can [ask a separate agent to diagnose it](https://github.com/dinoderek/engine/commit/428999fd851e6fac64ebb7d0022d7af7d563137b). The [recovery loop](https://github.com/dinoderek/engine/commit/e216fa9a019643b64077492a58c80b3f8bb52439) checks the answer against current conditions and the actions allowed for that failure, then verifies whether the intervention worked. The [default policy](https://github.com/dinoderek/engine/commit/b7f3873187f81c7b640d5dd487e35edff20f5860) limits repeated attempts and escalates unresolved incidents to the operator.

## Review and test evidence

### 19 December · Compare what reviewers saw with what landed

We began [recording each review round](https://github.com/dinoderek/engine/commit/41521df14b89384419d8de76801d1b1e2977139f), including the reviewed commit, findings and how the author handled them. A [delivery audit](https://github.com/dinoderek/engine/commit/868ca6f653c9599478e6d9a70b1a12c8bfa97bf2) compares that record with the commits that reached the repository. It flags missing approvals or uncovered changes on the [task timeline](https://github.com/dinoderek/engine/commit/55fd98167fc147a1b754f1895597f8569e302975) for investigation.

### 20 December · Make test runs comparable

Engine began collecting [structured test and coverage reports](https://github.com/dinoderek/engine/commit/0a5877fda5c1543b5e0b008dc21d5157b3f2eae8) from participating repositories. A short run of selected tests has a different baseline from a full suite. Engine [compares equivalent runs on the same host](https://github.com/dinoderek/engine/commit/905a1a323063250f549ab468e883f06ba04a1569) and reports machine load separately, so an operator can investigate a slowdown alongside [coverage and timing trends](https://github.com/dinoderek/engine/commit/be046bd697e7ffda00a6e712e77b092f631c5594).

[Mystery2 adopted the format](https://github.com/dinoderek/Mystery2/commit/73286e6e2f0f134e051e53fe89a70d0daeaa4163) the same day. When Engine requests a record, Mystery2 supplies the checks it ran, their results and timing, and any test and coverage reports they produced.

---

[Back to Engine](../README.md) · [Execution protocol](../docs/execution-protocol.md) · [Recovery policy](../docs/recovery-policy.md)
