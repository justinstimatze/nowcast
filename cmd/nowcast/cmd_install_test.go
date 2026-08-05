package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func readSettings(t *testing.T, path string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("settings.json is not valid JSON after write: %v", err)
	}
	return m
}

func commandsFor(t *testing.T, settings map[string]any, event string) []string {
	t.Helper()
	hooks, _ := settings["hooks"].(map[string]any)
	list, _ := hooks[event].([]any)
	var out []string
	for _, entry := range list {
		em, _ := entry.(map[string]any)
		inner, _ := em["hooks"].([]any)
		for _, h := range inner {
			hm, _ := h.(map[string]any)
			if c, ok := hm["command"].(string); ok {
				out = append(out, c)
			}
		}
	}
	return out
}

func TestMergeIsIdempotent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	exe := "/opt/bin/nowcast"

	added, _, err := mergeSettings(path, exe)
	if err != nil {
		t.Fatal(err)
	}
	if added != 4 {
		t.Fatalf("first merge added %d hooks, want 4", added)
	}

	added2, _, err := mergeSettings(path, exe)
	if err != nil {
		t.Fatal(err)
	}
	if added2 != 0 {
		t.Fatalf("second merge added %d hooks, want 0 — install must not duplicate on re-run", added2)
	}

	s := readSettings(t, path)
	if got := commandsFor(t, s, "PostToolUse"); len(got) != 1 || got[0] != exe+" bump" {
		t.Fatalf("PostToolUse = %v", got)
	}
	if got := commandsFor(t, s, "SessionStart"); len(got) != 1 || got[0] != exe+" start" {
		t.Fatalf("SessionStart = %v", got)
	}
}

func TestMergePreservesForeignSettings(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	original := `{
  "model": "opus",
  "hooks": {
    "PostToolUse": [
      {"matcher": "Bash", "hooks": [{"type": "command", "command": "/usr/local/bin/other-tool watch"}]}
    ]
  },
  "mcpServers": {"buddy": {"command": "buddy"}}
}`
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, _, err := mergeSettings(path, "/opt/bin/nowcast"); err != nil {
		t.Fatal(err)
	}

	s := readSettings(t, path)
	if s["model"] != "opus" {
		t.Error("merge dropped an unrelated top-level key")
	}
	if _, ok := s["mcpServers"]; !ok {
		t.Error("merge dropped mcpServers")
	}
	cmds := commandsFor(t, s, "PostToolUse")
	if len(cmds) != 2 {
		t.Fatalf("PostToolUse = %v, want the pre-existing hook plus ours", cmds)
	}
}

func TestMergeRefusesInvalidJSONRatherThanClobbering(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	broken := `{"model": "opus",}`
	if err := os.WriteFile(path, []byte(broken), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, _, err := mergeSettings(path, "/opt/bin/nowcast"); err == nil {
		t.Fatal("want an error on invalid settings.json")
	}
	data, _ := os.ReadFile(path)
	if string(data) != broken {
		t.Fatal("a failed merge must leave the user's file untouched")
	}
}

func TestMergePreservesFileMode(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(path, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := mergeSettings(path, "/opt/bin/nowcast"); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, want 0600 preserved — settings.json can hold MCP env values", info.Mode().Perm())
	}
}

func TestUnmergeLeavesForeignHooks(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	original := `{
  "hooks": {
    "PostToolUse": [
      {"matcher": "", "hooks": [{"type": "command", "command": "/usr/local/bin/other-tool bump"}]}
    ],
    "Stop": [
      {"matcher": "", "hooks": [{"type": "command", "command": "/usr/local/bin/hindcast record"}]}
    ]
  }
}`
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := mergeSettings(path, "/opt/bin/nowcast"); err != nil {
		t.Fatal(err)
	}

	removed, _, err := unmergeSettings(path)
	if err != nil {
		t.Fatal(err)
	}
	if removed != 4 {
		t.Fatalf("removed %d, want 4", removed)
	}

	s := readSettings(t, path)
	post := commandsFor(t, s, "PostToolUse")
	if len(post) != 1 || post[0] != "/usr/local/bin/other-tool bump" {
		t.Fatalf("PostToolUse = %v, want only the foreign hook", post)
	}
	stop := commandsFor(t, s, "Stop")
	if len(stop) != 1 || stop[0] != "/usr/local/bin/hindcast record" {
		t.Fatalf("Stop = %v, want hindcast's hook left alone", stop)
	}
}

func TestIsNowcastCmd(t *testing.T) {
	yes := []string{
		"/opt/bin/nowcast bump",
		"nowcast start",
		"/home/u/go/bin/nowcast watch --session x",
	}
	no := []string{
		"",
		"nowcast",
		"/usr/local/bin/other-tool bump",
		// A path that merely mentions the project must not match — this
		// is why the check is on the basename plus a known subcommand.
		"/home/u/Documents/nowcast/scripts/unrelated.sh run",
		"nowcast-helper bump",
	}
	for _, c := range yes {
		if !isNowcastCmd(c) {
			t.Errorf("isNowcastCmd(%q) = false, want true", c)
		}
	}
	for _, c := range no {
		if isNowcastCmd(c) {
			t.Errorf("isNowcastCmd(%q) = true, want false", c)
		}
	}
}
