# Harnesses

> **Owns:** the harness adapter contract, and what the core does with an adapter's answers. **Not here:** the `[harness.<name>]` launch lines and tiers an operator writes (`launch-lines.md`), each harness's quirks (the adapter packages' doc comments under `internal/harness/`), host config and placement (`hosts-and-sessions.md`), installing and signing in (`operator-setup.md`).

## The contract

The core knows a harness only through `internal/harness`'s `Adapter`; its
doc comments are the contract. What each answer drives:

| An adapter provides | The core |
| --- | --- |
| a session's launch: config, trust, flags, kickoff | runs the host's line with them; `release` has every adapter delete its per-session files |
| whether a session joins the remote-control daemon | joins only when allowed; a down daemon never refuses a spawn |
| one observation per `status`: quota, signed out, window state | unknown is never dead (only a window's exit is); a wait at a dialog is never typed into |
| optionally, a usage limit marker | a window that died with it set ends resumable (`session-signals.md`) |
| hook events in engine's terms, its denial, its unattended policy | runs the core hooks: `pre-tool-use` is the merge guard, `permission` applies the policy, `state` writes the state file, `prompt` records pane input |
| a transcript's prompts, as its prompt hook received them, marking those the harness injected | lets the prompt hook check a pane input was submitted, and drop one only the harness injected |
| its own hook entries | resolves `engine hook <entry> --harness <name>`; unknown ones exit 1, blocking nothing |
| `engine setup` steps, preflight failure advice, the user's plugin update | runs them after the host's, on hosts listing the harness; `engine upgrade` updates the caller first |
| the preflight kickoff, and whether state comes from hooks alone | fails a check whose window stayed open, skipped a step, or wrote no state file |
| optionally, per named API key: a home, its own login from stdin, an offline check, a smoke | `engine key` checks each path's mode and owner, swaps a staged login in, never smokes unasked |

A session never removes its own worktree, where its hooks run: without it none
runs, and their last state stays. Release removes it.

Each harness today:

| | Claude Code | Codex |
| --- | --- | --- |
| unattended permission request | denied, naming the Permission hard stop | Codex's auto-review, which never prompts |
| session state | its own session list; a run missing from it a minute after launch is at a startup dialog | the hooks' state file; a missing file is unknown |
| a limit's reset | the hook's, the quota reading's, else the stop message's `resets <time>`, the next such time in the host's zone | the state file's, else the quota reading's |
| a limit marker | the run's `limit.json` | none |
| folder trust | worktree, clone, plugin directory in `.claude.json`, under its lock | its profile; joined, engine's `config.toml` |
| an old plugin version | Claude keeps it while a session runs it | setup keeps it in engine's home while an older window lives |

**Adding a harness:** a package under `internal/harness/` that passes
`harnesstest`'s contract suite, a registry line, its `scripts/import-rules.tsv`
row, and its name in the `harness-names` lane. No other package names it.

For the prompt hook and the typed-text log, load `pane-input.md`.
