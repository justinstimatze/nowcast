#!/usr/bin/env bash
# Smoke test for the nowcast install/uninstall cycle.
#
# Runs against a throwaway HOME so it never touches the user's real Claude
# Code config. Verifies that install is idempotent, that it preserves
# hooks belonging to other tools, and that uninstall leaves nothing behind.
set -euo pipefail

NOWCAST_HOME=$(mktemp -d)
trap 'rm -rf "$NOWCAST_HOME"' EXIT

export HOME="$NOWCAST_HOME"
export NOWCAST_STATE_DIR="$NOWCAST_HOME/state"
mkdir -p "$HOME/.claude"

SETTINGS="$HOME/.claude/settings.json"
BIN="$NOWCAST_HOME/nowcast"

fail() { echo "FAIL: $*" >&2; exit 1; }

echo "→ building"
go build -o "$BIN" ./cmd/nowcast

echo "→ seeding settings.json with an unrelated tool's hook"
cat > "$SETTINGS" <<'JSON'
{
  "model": "opus",
  "hooks": {
    "Stop": [
      {"matcher": "", "hooks": [{"type": "command", "command": "/usr/local/bin/other-tool record"}]}
    ]
  }
}
JSON
chmod 600 "$SETTINGS"

echo "→ install without --write must not modify anything"
BEFORE=$(cat "$SETTINGS")
"$BIN" install > /dev/null
[ "$(cat "$SETTINGS")" = "$BEFORE" ] || fail "bare install modified settings.json"

echo "→ install --write"
"$BIN" install --write > /dev/null

echo "→ verify all three hooks landed"
for sub in start bump; do
  grep -q "nowcast $sub" "$SETTINGS" || fail "missing hook: nowcast $sub"
done
for event in SessionStart PostToolUse Stop; do
  grep -q "\"$event\"" "$SETTINGS" || fail "missing event: $event"
done

echo "→ verify the unrelated hook and unrelated keys survived"
grep -q "other-tool record" "$SETTINGS" || fail "install clobbered another tool's hook"
grep -q '"model"' "$SETTINGS" || fail "install dropped an unrelated top-level key"

echo "→ verify a backup was written"
ls "$HOME"/.claude/settings.json.nowcast-backup-* > /dev/null 2>&1 || fail "no backup written"

echo "→ verify file mode preserved at 0600"
MODE=$(stat -c%a "$SETTINGS" 2>/dev/null || stat -f%Lp "$SETTINGS")
[ "$MODE" = "600" ] || fail "settings.json mode became $MODE, want 600"

echo "→ install --write again is a no-op"
"$BIN" install --write | grep -q "already wired" || fail "second install was not idempotent"
COUNT=$(grep -c "nowcast bump" "$SETTINGS")
[ "$COUNT" = "2" ] || fail "expected exactly 2 bump hooks (PostToolUse + Stop), found $COUNT"

echo "→ install refuses to write over invalid JSON"
cp "$SETTINGS" "$NOWCAST_HOME/good.json"
printf '{"model": "opus",}' > "$SETTINGS"
if "$BIN" install --write > /dev/null 2>&1; then
  fail "install accepted invalid settings.json"
fi
grep -q '"model": "opus",}' "$SETTINGS" || fail "failed install did not leave the file untouched"
cp "$NOWCAST_HOME/good.json" "$SETTINGS"

echo "→ uninstall"
"$BIN" uninstall > /dev/null

echo "→ verify clean removal"
grep -q "nowcast" "$SETTINGS" && fail "settings.json still mentions nowcast"
grep -q "other-tool record" "$SETTINGS" || fail "uninstall removed another tool's hook"
grep -q '"model"' "$SETTINGS" || fail "uninstall dropped an unrelated top-level key"
[ ! -d "$NOWCAST_STATE_DIR" ] || fail "state dir survived uninstall"

echo "✓ smoke test passed"
