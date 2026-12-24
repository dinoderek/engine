# Dashboard style

> **Owns:** the dashboard's look: colour roles, themes and the theme control, type, state marks, fonts and the stylesheet check. **Not here:** what the dashboard shows (`dashboard.md`), its writes (`dashboard-writes.md`).

## Colour roles

Every colour in `internal/ui/static/app.css` is a role token. Raw values live only in its token blocks, which define the same roles: light; dark on a dark device unless the root carries `data-theme="light"`; dark whenever it carries `data-theme="dark"`.

| Role | For |
| --- | --- |
| ground | the page and every pane |
| wash | selected rows, inputs, code, the recommended choice, chips and notices, disabled buttons |
| line | hairlines |
| ink | text, rules, the primary button |
| muted | labels, IDs, timestamps |
| accent | links, focus, in progress, working |
| attention, attention-ground | an open question, a needs-feedback row or count, stale data; nothing else |
| done | done, resolved |
| danger | blocked, limited, destructive actions, refusals |
| phase-working, phase-reviewing, phase-gating, phase-ci, phase-operator | that phase's stretches on a slot timeline; never text |
| scrim | the dimmed page behind a sheet |

Text reaches 4.5:1 on its ground in both themes; status roles, 3:1. A failing dark value moves in lightness, never hue. The `theme-color` metas carry each theme's ground; the manifest, the light ground and accent.

## Type

Title (Inter 600), label (Inter 600, 12px), body (Inter 400, 14/22; 16px under 800px) and mono (IBM Plex Mono, 12/18). Mono is only for item IDs, hosts, code and paths. In a thread only the operator's name is bold; other authors are muted.

## Marks

State never rests on colour: a mark precedes each task summary and session state, drawn in borders, which forced colours keep. Filled dot: done. Thick ring: in progress, working. Thin muted ring: ready, waiting, live. Filled danger square: blocked (its label at medium weight), limited, unknown. Muted dash: exited, its label struck through.

A slot timeline draws each phase in a colour and a pattern: solid for working, hatched for the rest, danger for a usage limit, hollow for a wait to merge. A key names the phases shown, and a table says the same. A bar too narrow to tap reaches 44px on a phone.

## Theme control

The top bar's button cycles system, light and dark, kept in local storage. `internal/ui/static/theme.js` sets `data-theme` and the `theme-color` metas; it loads in `<head>`, not deferred, so the choice holds from the first paint. Without storage the page follows the device.

## Fonts

`internal/ui/static/fonts/` holds Inter 4.1's variable upright file and IBM Plex Mono 2.5.0 Regular, WOFF2 from their releases, each beside its SIL OFL text, served from the page's origin with `font-display: swap`.

## The check

`internal/ui/stylecheck_test.go` enforces these rules. `internal/ui/stylesheet_test.go` lists the selectors allowed the attention roles or mono font, and pins each font's SHA-256. `internal/cli/ledger_acceptance_test.go` proves the rules on the rendered page, in both themes at desktop and phone widths; it pins each role's value and repeats those selector lists, so a change to either updates it too.
