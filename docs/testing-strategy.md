# Testing strategy

> **Owns:** which test layer a claim belongs in, and the rules every test follows. **Not here:** the coverage target and the lanes that run tests (`quality-gates.md`).

## Layers

| Layer | How | Put a claim here when it is about… |
| --- | --- | --- |
| Unit | a table-driven test of a pure function | parsing, matching, comparison or rendering |
| Fake boundary | a fake `repo.Runner`, `session.RunFunc` or `dev.Tool` field returns canned output | how the code reacts to what git, go, Homebrew or the network say, especially their failures |
| Real process | real `git`, `go`, `sqlite3`, `tmux`, `node` or a Chromium browser in `t.TempDir()` or on a private socket (`tmux -L <unique name>`, killed afterwards) | actual storage transactions (including the in-process SQLite driver), worktrees, formatting or session operations |
| Command line | `cli.Run` or `dev.Tool.Main` with buffers | exit codes, usage text and verb dispatch |

Pick the lowest layer that can prove the claim; use a real process only when
a fake would assume the behaviour under test.

## Rules

- **A gate proves it fails.** Every check has a test that feeds it a
  violation and expects the failing exit code and message, and one that
  passes.
- **Parallel unless the process is needed.** A test calls `t.Parallel()`
  unless it sets the environment or the working directory (`t.Setenv`,
  `t.Chdir`); a serial test says why in a comment. Tests share no mutable
  package-level state.
- **No network, no home directory.** Use `httptest`, and write only under
  `t.TempDir()`.
- **Skip only for a missing tool.** A real-process test skips when its tool
  is absent; CI never skips. A tmux test
  never touches the default server, and never runs `caffeinate`.
- **Race detector where it can find something:** the `race` lane runs the
  suite under `-race` nightly on CI, and on a host once on an approved diff
  that touches concurrent code: a `go` statement, `sync` or `sync/atomic`,
  or an HTTP handler, in a non-test file.
- **No sleeps or wall-clock assertions.** Test durations by rendering a fixed
  value. A real-process test may poll, against a deadline, for another
  process's effect; it never asserts on a duration. One exception: the store's
  performance gate (`internal/control/bench_test.go`) fails an operation over
  10× its target. Under `-race` it checks answers only; the `unit` lane,
  which runs without it, enforces the time.
