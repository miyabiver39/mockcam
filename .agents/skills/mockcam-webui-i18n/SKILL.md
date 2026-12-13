---
name: mockcam-webui-i18n
description: >-
  Use this skill when modifying or extending the embedded Web Dashboard in internal/web/static/.
  Covers the file layout, adding i18n strings, the visual rules, API access and live updates.
---

# MockCam Web UI & i18n Guide

Plain HTML, CSS and JavaScript embedded with `go:embed`. No framework, no CDN, no build step:
the dashboard must work on an isolated test network.

| File | Content |
|---|---|
| `index.html` / `app.js` | Dashboard (Monitor, Log, Connections, System) |
| `login.html` / `login.js` | Sign-in page |
| `app.css` | All styles, dark by default, light via `prefers-color-scheme` |
| `i18n.js` | Strings for ja, en, zh, ko, es, fr, de and the language selector |

Public (no sign-in) assets are listed in `publicPaths` (`internal/web/security.go`).

## i18n

Add every new key to all 7 languages in `i18n.js`. Static text uses `data-i18n="key"`;
scripts call `t('key')`.

## Visual rules

A control surface, not a landing page: flat surfaces divided by hairlines, one accent colour,
monospaced tabular numerals for values, square corners. No gradients, glows, card grids,
emoji icons or decorative badges. Colours come from the variables in `app.css`.

## API access and live updates

- Use the `api()` helper: it sends `X-MockCam-UI: 1` and returns to `/login` on `401`.
- Insert server data with `textContent` (the `el()` helper), never `innerHTML`.
- `/ws` pushes `ptz` and `log` messages; status and clients are polled.
- Do not overwrite the profile editor while it has unapplied changes (`state.dirty`).
- New third-party code goes in `internal/licenses/licenses.go`.
