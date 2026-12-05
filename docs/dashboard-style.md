# Dashboard style

> **Owns:** the dashboard's look: colour roles, themes, type, fonts and the stylesheet check. **Not here:** what the dashboard shows (`dashboard.md`), its writes (`dashboard-writes.md`).

## Colour roles

Every colour in `internal/ui/static/app.css` is a role token. Raw values live only in its token blocks: light; dark on a dark device unless the root carries `data-theme="light"`; dark whenever it carries `data-theme="dark"`. Both define the same roles.

| Role | For |
| --- | --- |
| ground | the page and every pane |
| wash | selected rows, inputs, code, the recommended choice, disabled buttons |
| line | hairlines |
| ink | text, rules, the primary button |
| muted | labels, IDs, timestamps |
| accent | links, focus, in progress, working |
| attention, attention-ground | an open question, a needs-feedback row or count, stale data; nothing else |
| done | done, resolved |
| danger | blocked, limited, destructive actions, refusals |
| scrim | the dimmed page behind a sheet |

Text reaches 4.5:1 on its ground in both themes, and every status role 3:1. A failing dark value moves in lightness, never in hue. The `theme-color` metas carry each theme's ground; the manifest, the light ground and accent.

## Type

Title (Inter 600), label (Inter 600, 12px), body (Inter 400, 14/22; 16px under 800px) and mono (IBM Plex Mono, 12/18). Mono is only for item IDs, hosts, code and paths.

## Fonts

`internal/ui/static/fonts/` holds Inter 4.1's variable upright file and IBM Plex Mono 2.5.0 Regular, WOFF2 from their releases, each beside its SIL OFL text, served from the page's origin with `font-display: swap`.

## The check

`internal/ui/stylecheck_test.go` holds `app.css` to these rules. The selectors allowed the attention roles or the mono font are listed in `internal/ui/stylesheet_test.go`; a new use adds its selector there. That file also pins each font's SHA-256.
