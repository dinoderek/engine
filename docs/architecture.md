# Architecture

> **Owns:** the components, the layers and their import rules, and the decisions new code must respect. **Not here:** each component's design (the load-on-demand docs in `AGENTS.md`), file locations (`project-structure.md`).

## Components

Two programs share one Go module:

- **`engine`**, the product: `cmd/engine` → `internal/cli` → one package per
  command. The server side: `internal/control` holds records, transactions
  and HTTP; `internal/reconcile` decides each pass from a View;
  `internal/controlrun` builds the View and applies the actions; `internal/telegram` delivers the operator inbox beside it. The
  gate record is the leaf `internal/gate`; `internal/control`,
  `internal/hostops`, `internal/gatewrite`, `internal/gatecmd` and `internal/timings` may import it. Hosts are reached through `internal/remote`, whose peer
  `internal/hostops` runs on the host. `internal/hostops`, `internal/setup` and
  `internal/upgrade` see a harness only through the `internal/harness`
  `Adapter` interface.
- **`dev`**, the tooling behind `./dev`: `devtools/cmd/dev` →
  `devtools/internal/dev` (verbs) → `affected` (selection), `checks` → `lanes`, `baseline`, `repo`.

## Layers and import rules

- **Product and tooling cannot import each other.** Gates stay independent
  of code they check, and `engine` ships nothing from `devtools/`.
- **Packages use only listed imports.** Command packages compose leaves
  that import no first-party code. Add each new package's rule alongside it.

## Decisions new code must respect

- **One binary, `engine`, for macOS and Linux.**
- **External tools use injectable CLI runners**; the
  server exposes a versioned HTTP API. Control storage uses `database/sql` with
  `modernc.org/sqlite`, in process.
- **Coordination derives decisions from records and host observations.**
  The server persists intent and execution identities. Its coordinator
  merges tasks and never edits code.
- **The coordinator stays model-free.** A recovery diagnosis is a
  short-lived harness process on a host; the coordinator validates its
  answer against the policy and live records before it applies it.
- **Records are reached only through `Store.Read` and `Store.Write`**, by the
  typed accessors of their `Tx`, each scoped accessor one indexed query; SQL never leaves
  `internal/control`.
- **The reconcile core reads only its View**, with no CLI assumptions.
- **Tooling is Go too:** a lane is one external command or a tested
  `dev check` subcommand.
