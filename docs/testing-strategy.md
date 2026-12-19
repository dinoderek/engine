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
  unless it sets the environment or working directory (`t.Setenv`,
  `t.Chdir`), and then says why. Tests share no mutable package state.
  Hold `syscall.ForkLock`'s read lock while writing a script a test runs,
  or running it can fail with "text file busy".
- **No network, no home directory.** Use `httptest`, and write only under
  `t.TempDir()`.
- **Skip only for a missing tool;** CI never skips. A tmux test never
  touches the default server or runs `caffeinate`.
- **Race detector where it can find something:** the `race` lane runs the
  suite under `-race` nightly on CI, and on a host once on an approved diff
  that touches concurrent code: a `go` statement, `sync` or `sync/atomic`,
  or an HTTP handler, in a non-test file.
- **No sleeps or wall-clock assertions.** Test durations by rendering a fixed
  value. A real-process test may poll, against a deadline, for another
  process's effect; it never asserts on a duration. One exception: the store's
  performance gate (`internal/control/bench_test.go`) runs serially and fails
  an operation over 10× its target; under `-race` it checks answers only.
