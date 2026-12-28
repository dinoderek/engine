# Harnesses

> **Owns:** the harness adapter contract, and what the core does with an adapter's answers. **Not here:** the `[harness.<name>]` launch lines and tiers (`launch-lines.md`), each harness's quirks (its package's doc comments under `internal/harness/`), host config and placement (`hosts-and-sessions.md`), installing and signing in (`operator-setup.md`).

## The contract

The doc comments of `internal/harness`'s `Adapter` are the contract. Each
answer drives:

| An adapter provides | The core |
| --- | --- |
| a session's launch: config, trust, flags, kickoff | runs the host's line with them; `release` has every adapter delete its per-session files |
| whether a session joins the remote-control daemon | joins only when allowed; a down daemon never refuses a spawn |
| one observation per `status`: quota, signed out, window state | unknown is never dead (only a window's exit is); a wait at a dialog is never typed into |
| optionally, a usage limit marker | a window that died with it set ends resumable (`session-signals.md`) |
| optionally, a diagnosis: a one-shot command with no acting tool or customization, on the usual sign-in, its answer and usage, its sign-in check | `engine host diagnose` refuses (`config`) a signed-out harness, else runs the pinned binary in an empty scratch directory, on an allowlisted environment (`keptVars` in `internal/hostops/diagnose.go`) and the adapter's variables, killing its process group at the timeout; the answer is unchecked |
| hook events in engine's terms, its denial, its unattended policy | runs: `pre-tool-use` is the merge guard, `permission` applies the policy, `state` writes the state file, `prompt` records pane input, `conversation` a kept session's |
| a transcript's prompts, marking those the harness injected | lets the prompt hook check a pane input, and drop an injected one |
| whether it holds conversations engine names; the calling one's directory; compaction; document addresses | then opens kept sessions (`initiative-sessions.md`) |
| optionally, a transcript's subagents | times reviewers in the run summary (`run-archive.md`) |
| its own hook entries | resolves `engine hook <entry> --harness <name>`; an unknown name or entry exits 1, blocking nothing |
| `engine setup` steps, preflight failure advice, the user's plugin update | runs them after the host's, on hosts listing the harness; `engine upgrade` updates the caller first |
| the preflight kickoff, and whether state comes from hooks alone | fails a check whose window stayed open, skipped a step, or wrote no state file |
| optionally, per named API key: a home, its login from stdin, an offline check, a smoke, an unjoined launch on that login | `engine key` checks each path's mode and owner, and swaps a staged login in; spawn checks the key first |

A session never removes its worktree: without it no hook runs. Release
removes it.

Each harness today:

| | Claude Code | Codex |
| --- | --- | --- |
| unattended permission request | denied, naming the Permission hard stop | Codex's auto-review, which never prompts |
| session state | session list; a run missing a minute after launch is at a startup dialog | hooks and stored turns, including keyed API authentication |
| a limit's reset | the hook's, the quota reading's, else the stop message's `resets <time>`, the next such time in the host's zone | the state file's, else the quota reading's |
| a limit marker | the run's `limit.json` | none |
| folder trust | worktree, clone, plugin directory in `.claude.json`, under its lock | its profile; joined, engine's `config.toml` |
| named conversations | yes | no |
| an old plugin version | Claude keeps it while a session runs it | setup keeps it in engine's home while an older window lives |

**Adding a harness:** a package under `internal/harness/` that passes
`harnesstest`'s contract suite, a registry line, its `scripts/import-rules.tsv`
row, and its name in the `harness-names` lane. No other package names it.

For the prompt hook or typed-text log, load `pane-input.md`.
