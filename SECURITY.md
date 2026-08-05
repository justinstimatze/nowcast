# Security

## Reporting a vulnerability

Email **justin@justinstimatze.com** with `nowcast-security` in the subject. Please do not file public GitHub issues for suspected vulnerabilities.

Expect a response within a week. Fixes for high-severity issues will be published as patch releases; disclosure follows the fix.

## Threat model

nowcast runs entirely on your local machine and makes no network calls at all — not to Anthropic, not anywhere. There is no opt-in network feature and no API key handling. Its security posture is about what it writes to disk, what it executes, and what it changes in your Claude Code configuration.

### What nowcast stores and where

State lives under `$XDG_STATE_HOME/nowcast` (default `~/.local/state/nowcast`), overridable with `NOWCAST_STATE_DIR`.

| artifact | path | contents |
|---|---|---|
| activity marker | `<state>/sessions/<session-id>/activity` | empty file; the timestamp *is* the mtime |
| watcher record | `<state>/sessions/<session-id>/watcher.json` | watcher PID + start-time token, anchor PID + start-time token, cwd, spawn time, threshold integers |
| watcher lock | `<state>/sessions/<session-id>/watcher.lock` | empty; exists to hold an flock |
| log | `<state>/nowcast.log` (and `.log.1`) | timestamps, the basename of a session's directory, session IDs, and notifier error text. Rotates at 2 MB across two segments |
| settings backup | `<settings.json>.nowcast-backup-YYYYMMDD-HHMMSS` | verbatim copy of your settings.json from just before an install or uninstall |

The log records failures only, so it is normally empty. Nothing derived from your conversation reaches it — the most identifying thing it can contain is a project directory's basename and a Claude Code session UUID.

Session directories are 0700 and files are 0600. Backup files inherit the mode of the `settings.json` they copy. A settings file you wrote 0600 keeps that mode in its backup.

### What never touches disk

- **Prompt text, tool arguments, tool results, file contents.** The hooks read their stdin payload only to pull `session_id` and `cwd`; everything else in the payload is discarded unparsed. Nothing derived from your conversation is written anywhere.
- **Anything at all, on the `bump` path, beyond an mtime.** The per-tool-call hook's entire effect is `utimensat` on one empty file.

The `cwd` is stored, in the watcher record and in the notification title. That is a filesystem-path-level disclosure to anyone who can read your state directory or see your desktop notifications — see below.

### Adversary access levels

**Local attacker with your user privileges.**
- Can read the state directory: which projects you have sessions in, when you last touched each, and the PIDs involved. Same threat model as your shell history.
- Can modify `settings.json` to redirect hooks. nowcast adds no attack surface here that any other hook-installing tool does not.
- Mitigation: standard Unix filesystem permissions.

**Someone looking at your screen.**
- Notifications carry the *basename* of the session's working directory, e.g. `nowcast — acme-billing`. On a shared screen or a screenshare, that leaks project names. Set `notifyCommand` to something that suppresses the title if this matters.

**Attacker who can write your project directory.**
- Can drop a `.nowcast.json` that sets `notifyCommand`, which nowcast will execute. **This is arbitrary command execution from a project-local file.** It is the same trust posture as a `Makefile` or a `.git/hooks/` script in a repo you build, but it is worth stating outright: do not enable nowcast in a project directory you would not run `make` in. The command is executed directly via `exec` with no shell anywhere in the path, so a `notifyCommand` string cannot inject extra commands through metacharacters — but the program named in it runs with your privileges.
- Can also set `ttlSeconds` absurdly high, silently disabling the warnings. `nowcast status` prints the resolved values and the file they came from, which is how you would notice.

**Attacker who can write your state directory.**
- Can forge an activity marker to suppress a warning.
- Can forge a watcher record, but not usefully aim the `SIGTERM` that `nowcast stop` sends. The record carries the watcher's own start time alongside its PID, and `stop` skips any record whose PID no longer matches that start time — so a record naming an arbitrary process is ignored rather than signalled. Forging the start time as well requires reading it from the target process, which anyone with write access to your state directory can already do; the resulting signal is sent with your privileges, so it grants no escalation. It lets an attacker who is already you kill processes that are already yours.
- The same start-time check is what stops a recycled PID from making a dead session look permanently watched, which would otherwise leave that session with no warnings and nothing saying why.

**Network attacker.**
- No attack surface. nowcast opens no sockets.

### The watcher process

`SessionStart` spawns a detached background process that outlives the hook. It:

- holds an exclusive `flock` on its session directory, so exactly one watcher exists per session regardless of how many times `SessionStart` fires;
- exits when its anchor process is gone, checked every poll. The anchor is identified by PID *and* its start time, so a recycled PID does not keep a dead session's watcher alive — read from `/proc/<pid>/stat` field 22 on Linux, and from `ps -o lstart=` on macOS and the BSDs. Signal 0 runs first and a dead process short-circuits there, so the `ps` invocation only happens while the session is live. If `ps` cannot be run at all, the check degrades to signal-0 reachability alone and cannot distinguish a recycled PID;
- exits unconditionally after 30 days, as a backstop against a bug in the above;
- clears its own record on `SIGTERM`/`SIGINT` and on normal exit, so a stale record never blocks a replacement.

If you want to be sure nothing is running: `nowcast stop --all`.

### Install-time risks

- `nowcast install --write` modifies `~/.claude/settings.json` (or `./.claude/settings.json` with `--project`). A timestamped backup is written first. **Backups are not auto-deleted** — rotate them yourself if you re-install repeatedly.
- `install` refuses to write if the existing `settings.json` is not valid JSON, leaving your file untouched rather than replacing it with a fresh one.
- The merge is idempotent and matches on the exact command string, so re-running adds nothing and hooks belonging to other tools are never touched. `uninstall` removes only entries whose binary basename is `nowcast` *and* whose first argument is one of `start`, `bump`, `watch`.
- Concurrent `install` invocations are not file-locked and can race. Don't run install in parallel.
- `install` defaults to printing the change rather than applying it. Applying it takes `--write`.

### Supply chain

nowcast is a pure-Go binary with no third-party runtime dependencies — `go.mod` has no `require` entries.

The module path is `github.com/justinstimatze/nowcast`. Install via `go install github.com/justinstimatze/nowcast/cmd/nowcast@VERSION`. Pin a tagged version in scripted installs.

### Uninstall guarantees

`nowcast uninstall` removes nowcast's hooks from `settings.json` (backing it up first), terminates every running watcher, and deletes the state directory unless `--keep-state` is passed. It never writes to `CLAUDE.md`, so there is nothing to strip there. One command, full removal.
