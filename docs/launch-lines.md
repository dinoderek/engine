# Launch lines and tiers

> **Owns:** the `[harness.<name>]` launch lines and tiers an operator writes in `hosts.toml`, and the rules for them. **Not here:** the adapter contract (`harnesses.md`), the hosts and placement (`hosts-and-sessions.md`).

`{model}` and `{effort}` come from the tier or role; `{name}` is `<repo>-<task>`; `{title}` is the app title.

```toml
[harness.claude]
max_sessions = 8        # across all hosts: a budget lever
launch = "{bin} --permission-mode auto --model {model} --effort {effort} -n {title} --remote-control {title}"
tiers.planner  = { model = "fable",  effort = "medium" }
tiers.reviewer = { model = "opus",   effort = "medium" }
tiers.deep     = { model = "opus",   effort = "high" }
tiers.standard = { model = "opus",   effort = "medium" }
tiers.light    = { model = "sonnet", effort = "medium" }

[harness.codex]
max_sessions = 2
launch = "{bin} --sandbox workspace-write -a on-request -c approvals_reviewer=auto_review -c sandbox_workspace_write.network_access=true -m {model} -c model_reasoning_effort={effort}"
tiers.planner  = { model = "gpt-6.3-astra", effort = "medium" }
tiers.reviewer = { model = "gpt-6.2-sol",   effort = "high" }
tiers.deep     = { model = "gpt-6.3-astra", effort = "medium" }
tiers.standard = { model = "gpt-6.2-sol",   effort = "high" }
tiers.light    = { model = "gpt-6.2-sol",   effort = "medium" }
```

Rules for the lines:

- **Tiers and roles:** map every card tier. Left out, the roles `planner`,
  `reviewer`, `decider` (unattended questions) and `initiative` (kept
  sessions) run at `deep`, `diagnostician` (recovery) at `light`.
- **Models:** an alias for the latest, else its name.
- **Effort:** `minimal`, `low`, `medium` or `high`, never above.
- **Claude:** keep `--permission-mode auto` and
  `-n {title} --remote-control {title}`.
- **Codex:** keep the `workspace-write` sandbox with auto-review deciding
  what crosses it (`approval_policy = "never"` leaves it nothing
  to review), and network access, for `gh` and `git push`. Set no
  writable root and no `--add-dir`: a joined session refuses both, so such
  lines keep sessions embedded, and `spawn` warns.
- **Named API keys:** use embedded Codex and the built-in OpenAI provider.
