#!/usr/bin/env bash
# Pipeline integration test for nowcast.
#
# Walks a synthetic Claude Code session through the real hook entry points
# with hand-crafted JSON on stdin, and verifies the behaviour that unit
# tests cannot reach — that a detached watcher actually starts, actually
# fires a notification when the threshold is crossed, does NOT fire a
# second time for the same idle stretch, re-arms after activity, and dies
# when told to.
#
# The notifier is replaced with a script that appends to a log, so the
# warning is observable without a desktop. Thresholds are compressed to
# seconds. Runs against a throwaway HOME and state dir; no network.
set -euo pipefail

PACES_HOME=$(mktemp -d)
PROJECT=$(mktemp -d)
trap 'rm -rf "$PACES_HOME" "$PROJECT"' EXIT

export HOME="$PACES_HOME"
export NOWCAST_STATE_DIR="$PACES_HOME/state"
mkdir -p "$HOME/.claude"

BIN="$PACES_HOME/nowcast"
NOTIFY_LOG="$PACES_HOME/notifications.log"
SESSION="paces-session-12345678"
WATCHER_JSON="$NOWCAST_STATE_DIR/sessions/$SESSION/watcher.json"
ACTIVITY="$NOWCAST_STATE_DIR/sessions/$SESSION/activity"
: > "$NOTIFY_LOG"

fail() { echo "FAIL: $*" >&2; dump; exit 1; }
dump() {
  {
    echo "--- notifications ($(notifications)) ---"
    cat "$NOTIFY_LOG" 2>/dev/null
    echo "--- watcher record ---"
    cat "$WATCHER_JSON" 2>/dev/null || echo "(absent)"
    echo "--- status ---"
    "$BIN" status 2>&1 || true
  } >&2
}
notifications() { wc -l < "$NOTIFY_LOG" | tr -d ' '; }

echo "→ building"
go build -o "$BIN" ./cmd/nowcast

echo "→ installing a fake notifier"
cat > "$PACES_HOME/fake-notify" <<'SH'
#!/usr/bin/env bash
printf '%s | %s\n' "$1" "$2" >> "$NOTIFY_LOG"
SH
chmod +x "$PACES_HOME/fake-notify"
export NOTIFY_LOG

# warnAt = ttl - lead - poll = 8 - 5 - 1 = 2s idle, checked every 1s.
# leadSeconds is a floor, so the poll interval comes out of the trigger
# rather than out of the warning the user is promised.
cat > "$PROJECT/.nowcast.json" <<JSON
{
  "ttlSeconds": 8,
  "leadSeconds": 5,
  "pollSeconds": 1,
  "notifyCommand": ["$PACES_HOME/fake-notify"]
}
JSON

hook_json() {
  printf '{"session_id":"%s","cwd":"%s","hook_event_name":"%s"}' "$SESSION" "$PROJECT" "$1"
}

echo "→ SessionStart: spawn the watcher"
# Anchor explicitly to this script's shell: without it the watcher would
# anchor to whatever invoked the script, which may exit mid-test.
hook_json SessionStart | "$BIN" start --anchor-pid $$ -v

for _ in 1 2 3 4 5 6 7 8 9 10; do
  [ -f "$WATCHER_JSON" ] && break
  sleep 0.2
done
[ -f "$WATCHER_JSON" ] || fail "watcher record never appeared"

# Read the PID from `status --json`, whose `watcherPid` key is
# unambiguous. Grepping watcher.json for "pid" would match the nested
# anchor.pid first — which is this script's own shell, and therefore
# passes every liveness check no matter what the watcher does.
WATCHER_PID=$("$BIN" status --json | sed -n 's/.*"watcherPid": *\([0-9]*\).*/\1/p' | head -1)
[ -n "$WATCHER_PID" ] || fail "no watcherPid in status --json"
[ "$WATCHER_PID" != "$$" ] || fail "watcherPid is this shell — reading the wrong field"
kill -0 "$WATCHER_PID" 2>/dev/null || fail "watcher $WATCHER_PID is not running"

# The watcher must record its own identity, not just its PID: `stop` refuses
# to signal a record whose PID no longer matches the recorded start time, and
# without this field that check silently degrades to a bare PID match.
grep -q '"self"' "$WATCHER_JSON" || fail "watcher record carries no self identity"
SELF_PID=$(sed -n '/"self"/,/}/p' "$WATCHER_JSON" | sed -n 's/.*"pid": *\([0-9]*\).*/\1/p' | head -1)
[ "$SELF_PID" = "$WATCHER_PID" ] || fail "self.pid ($SELF_PID) != watcher pid ($WATCHER_PID)"

echo "  watcher $WATCHER_PID up, self-identity recorded"

echo "→ a second SessionStart must not spawn a second watcher"
hook_json SessionStart | "$BIN" start --anchor-pid $$
sleep 1
COUNT=$(pgrep -c -f "nowcast watch --session $SESSION" || true)
[ "$COUNT" = "1" ] || fail "expected 1 watcher process, found $COUNT"

echo "→ PostToolUse keeps the session looking active"
[ -f "$ACTIVITY" ] || fail "no activity marker after start"
for _ in 1 2 3; do
  hook_json PostToolUse | "$BIN" bump
  sleep 1
done
[ "$(notifications)" = "0" ] || fail "warned while the session was still active"

echo "→ Stop, then go idle past the threshold"
hook_json Stop | "$BIN" bump
sleep 4
[ "$(notifications)" = "1" ] || fail "expected exactly 1 notification, got $(notifications)"
grep -q "$(basename "$PROJECT")" "$NOTIFY_LOG" || fail "notification title lacks the project name"
grep -qi "cache" "$NOTIFY_LOG" || fail "notification body does not mention the cache"
echo "  fired: $(cat "$NOTIFY_LOG")"

echo "→ staying idle must not warn again for the same stretch"
sleep 4
[ "$(notifications)" = "1" ] || fail "watcher spammed: $(notifications) notifications"

echo "→ activity re-arms the warning"
hook_json PostToolUse | "$BIN" bump
sleep 1
[ "$(notifications)" = "1" ] || fail "warned immediately after activity resumed"
sleep 4
[ "$(notifications)" = "2" ] || fail "expected a second warning after re-arming, got $(notifications)"

echo "→ a turn in flight suppresses the warning"
: > "$NOTIFY_LOG"
hook_json UserPromptSubmit | "$BIN" busy
sleep 4
[ "$(notifications)" = "0" ] || fail "warned while a turn was in flight ($(notifications) notifications)"
"$BIN" status --json | grep -q '"busy": true' || fail "status does not report the session busy"

echo "→ the turn ending re-arms it"
hook_json Stop | "$BIN" bump
"$BIN" status --json | grep -q '"busy": false' || fail "Stop did not clear the busy marker"
sleep 4
[ "$(notifications)" = "1" ] || fail "did not warn after the turn ended, got $(notifications)"

echo "→ status reports the session"
"$BIN" status | grep -q "$(basename "$PROJECT")" || fail "status does not list the session"
"$BIN" status --json | grep -q '"watcherUp": true' || fail "status --json does not report the watcher up"

echo "→ stop --all terminates the watcher and clears its record"
"$BIN" stop --all > /dev/null
for _ in 1 2 3 4 5 6 7 8 9 10; do
  kill -0 "$WATCHER_PID" 2>/dev/null || break
  sleep 0.2
done
kill -0 "$WATCHER_PID" 2>/dev/null && fail "watcher $WATCHER_PID survived stop"
[ ! -f "$WATCHER_JSON" ] || fail "watcher record survived a clean shutdown"

echo "→ a disabled project starts no watcher"
printf '{"enabled": false}' > "$PROJECT/.nowcast.json"
hook_json SessionStart | "$BIN" start --anchor-pid $$
sleep 1
[ ! -f "$WATCHER_JSON" ] || fail "watcher started despite enabled:false"

echo "→ a config that could warn too late is rejected, not accepted quietly"
printf '{"pollSeconds": 60, "leadSeconds": 60}' > "$PROJECT/.nowcast.json"
ERR=$(hook_json SessionStart | "$BIN" start --anchor-pid $$ 2>&1 || true)
case "$ERR" in
  *"wider than the lead"*) ;;
  *) fail "bad config produced no explanation, got: $ERR" ;;
esac
[ ! -f "$WATCHER_JSON" ] || fail "watcher started on a rejected config"

echo "✓ paces passed"
