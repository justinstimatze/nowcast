# nowcast

Issued 0400 UTC for the period ending 0405 UTC.

**SEA AREA PROMPT CACHE.** Idle four minutes, becoming expired later.
Visibility good, then very poor. Rewriting at full rate. Moderate or
rough, occasionally very expensive.

There are warnings of gales.

---

`nowcast` warns you before an idle Claude Code session loses its prompt
cache. One desktop notification, from a local watcher that never calls the
Anthropic API.

## The general synopsis

Anthropic's prompt cache is a prefix cache with a TTL. Come back to a
session inside that window and the accumulated context is re-read at
roughly a tenth of the base input price. Come back one second late and the
whole thing is written again at 1.25x, or 2x on the one-hour tier.

Nothing degrades on the way there. The price holds at a tenth until the
TTL and is full rate immediately after, and the size of the bill is set by
how much context had accumulated by then. A session you have been building
all afternoon pays the most for the same one-second overshoot.

It does **not** keep a session warm by sending traffic.
[docs/DESIGN.md](docs/DESIGN.md) has the reasoning for leaving that on the
table.

## Making port

```
make install          # builds ./cmd/nowcast into $GOBIN
nowcast install       # prints the settings.json wiring
nowcast install --write
```

`install` prints by default, because `--write` changes what your machine
does on every turn. `--write` backs up the existing `settings.json` first
and merges idempotently — re-running adds nothing, and hooks belonging to
other tools are left alone. Add `--project` to wire
`./.claude/settings.json` instead of the user-global file.

Hooks load at session start, so restart Claude Code afterward. Then:

```
nowcast status
```

Being wired into `settings.json` and having a watcher actually running are
two different facts. `status` reports the second one.

## Stations reporting

| Hook | Command | Why |
| --- | --- | --- |
| `SessionStart` | `nowcast start` | brings up the watcher for this session |
| `UserPromptSubmit` | `nowcast busy` | marks a turn in flight |
| `PostToolUse` | `nowcast bump` | keeps a long-running turn from looking idle |
| `Stop` | `nowcast bump` | ends the turn and starts the idle clock |

The watcher is a detached process, one per session, holding an exclusive
lock on the session's state directory. It exits when the Claude Code
process that spawned it is gone.

While a turn is in flight the watcher says nothing. During a long
operation the cache may well be lapsing — a tool call that runs for six
minutes makes no API requests either — but you cannot do anything about
it, because anything you type queues behind the running turn. A warning
you cannot act on is noise, so it is held until the turn ends. Turns that
outrun the TTL are recorded in the log instead, where the pattern across
many of them is the thing worth reading.

## Setting the barometer

`.nowcast.json` in the project — nearest one wins, searched upward from
the session's working directory — layered over
`~/.config/nowcast/config.json`. Keys merge individually, so a project
file overriding `ttlSeconds` still inherits your global `leadSeconds`.

```json
{
  "ttlSeconds": 300,
  "leadSeconds": 120,
  "pollSeconds": 15,
  "enabled": true
}
```

- **`ttlSeconds`** — how long you believe the cache holds for this
  project's sessions. Default 300, matching the 5-minute ephemeral tier.
- **`leadSeconds`** — the warning you are guaranteed before the lapse.
  This is a floor. A notification lands somewhere in a one-poll window, so
  the trigger is `ttlSeconds - leadSeconds - pollSeconds`, which puts the
  latest possible delivery exactly `leadSeconds` ahead and the earliest a
  poll interval earlier still. At the defaults you get between two minutes
  and two minutes fifteen.
- **`pollSeconds`** — the watcher's check interval, and the width of that
  delivery window. It must stay under `leadSeconds`, or the window is
  wider than the guarantee it exists to make, and config load rejects the
  combination with an error naming the consequence.
- **`notifyCommand`** — array; overrides the notifier. Title and body are
  appended as the last two arguments. Defaults to `notify-send` on Linux
  and `osascript` on macOS.

A running watcher reads its config once, at spawn. `nowcast stop`, then a
new session, picks up a change.

## Gale warning: `ttlSeconds: 3600`

Some sessions get the one-hour cache tier, and raising `ttlSeconds` for
those is the whole reason the knob exists. Raise it only for a project
whose sessions you have confirmed are on the long tier.

Set it too high and the warning arrives after the cache is already gone —
the full rewrite, plus the false confidence that something was watching.
Set it too low and you dismiss a notification. When unsure, leave it at
300.

Which sessions get which tier is not settled, and Anthropic's
documentation does not say. The obvious guess — that a session inherits a
regime when it is created and keeps it — is measurably wrong; sessions
have been observed changing behaviour partway through their own lives.
`docs/DESIGN.md` records what that leaves, and what would be needed to
choose between the remaining explanations.

## Instruments

```
nowcast status [--json]   every tracked session, idle time, watcher state
nowcast stop [--all]      stop watchers (this directory, or everywhere)
nowcast install [--write] print or apply the hook wiring
nowcast uninstall         remove the hooks, stop watchers, drop state
nowcast version
```

`status --json` is a stable shape, suitable for a status line.

## The log

One directory per session under `$XDG_STATE_HOME/nowcast` (or
`~/.local/state/nowcast`), holding an activity marker and a record of the
attached watcher. `NOWCAST_STATE_DIR` overrides the location. Dead
sessions are pruned after seven days by the next `SessionStart`.

A rotating `nowcast.log` sits alongside them, recording warnings fired and
notifier failures. The watcher has no other way to report those: it runs
detached with stderr closed, so a notifier that fails every single time
looks from the outside like a session that never goes idle. `nowcast
status` prints the path.

Nothing is written into your project except the `.nowcast.json` you choose
to create.

## Sailing directions

```
make check    # gofmt, go vet, go test ./...
make build    # ./nowcast with the version baked in
```

`scripts/smoke.sh` exercises the install/uninstall cycle against a
throwaway `HOME`. `scripts/paces.sh` drives the real hooks through a
synthetic session and asserts that the warning fires once at the right
moment, stays quiet while the session is still idle, and fires again after
activity resumes. Both run against throwaway directories. Neither makes a
network call.

## Contact

justin@justinstimatze.com
