# Changelog

## Unreleased

## [0.1.0] — 2026-08-05 — first cut

Warns before an idle Claude Code session loses its prompt cache, so
returning to it costs a cache read rather than a full-context rewrite.

`docs/DESIGN.md` records what the thresholds are derived from, the one
thing Anthropic's caching docs don't answer (which TTL tier a given session
is on), and why a keepalive that would eliminate the cliff outright is
deliberately not built.

### Added

- **`nowcast start` / `nowcast bump` hooks and a detached watcher.**
  `SessionStart` brings up one watcher per session; `PostToolUse` and
  `Stop` move an activity marker. The watcher polls the marker and fires
  a single desktop notification when idle time crosses
  `ttlSeconds - leadSeconds`, re-arming when activity resumes.
- **Config in `.nowcast.json`**, nearest-file-wins from the session's
  working directory, layered over `~/.config/nowcast/config.json` and
  merged key-by-key. `ttlSeconds`, `leadSeconds`, `pollSeconds`,
  `notifyCommand`, `enabled`.
- **`nowcast status [--json]`** — every tracked session, its idle time,
  and whether a watcher is actually running. Answers "is this on?",
  which is a different question from "is this installed?".
- **`nowcast install [--write] [--project]`** — idempotent `settings.json`
  merge that backs up first, refuses to write over invalid JSON, preserves
  file mode, and leaves other tools' hooks alone. Prints by default;
  writing takes `--write`.
- **`nowcast uninstall`**, **`nowcast stop [--all]`**, **`nowcast version`**.
- **A rotating log** at `<state>/nowcast.log`, because the watcher is
  spawned with stderr set to nil. Without it, a notifier that fails every
  time is indistinguishable from a session that never goes idle, and the
  tool looks like it is working while warning nobody. `status` prints the
  path.

### Notes on the defaults

`ttlSeconds` defaults to 300, matching the 5-minute ephemeral tier that
Claude Code has used by default since March 2026, rather than the 1-hour
tier some sessions get. A warning that comes early costs a
dismissed notification. One that comes late costs the whole rewrite, after
the fact. When the tier is unknown, the cheap mistake is the right one.

`pollSeconds` defaults to 15 rather than the brief's suggested 60. See
`WHAT_DIDNT_WORK.md`.
