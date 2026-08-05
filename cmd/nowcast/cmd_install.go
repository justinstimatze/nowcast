package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/justinstimatze/nowcast/internal/session"
)

// hookWiring is the set of Claude Code hooks nowcast needs.
//
// PostToolUse keeps a long-running turn from looking idle — without it a
// twenty-minute build would trigger a warning while the session is
// plainly in use. Stop marks the moment the idle clock actually starts,
// which is the measurement that matters. SessionStart brings the watcher
// up. UserPromptSubmit marks the turn in flight, so a long operation does
// not produce a warning the user cannot act on.
func hookWiring(exe string) []struct{ Event, Command string } {
	return []struct{ Event, Command string }{
		{"SessionStart", exe + " start"},
		{"UserPromptSubmit", exe + " busy"},
		{"PostToolUse", exe + " bump"},
		{"Stop", exe + " bump"},
	}
}

func cmdInstall(args []string) {
	fl := flag.NewFlagSet("install", flag.ContinueOnError)
	fl.SetOutput(os.Stderr)
	write := fl.Bool("write", false, "apply the change to settings.json instead of printing it")
	project := fl.Bool("project", false, "wire into ./.claude/settings.json instead of ~/.claude/settings.json")
	if err := fl.Parse(args); err != nil {
		os.Exit(2)
	}

	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintf(os.Stderr, "nowcast install: cannot find own path: %s\n", err)
		os.Exit(1)
	}
	if abs, err := filepath.Abs(exe); err == nil {
		exe = abs
	}

	path, err := settingsPath(*project)
	if err != nil {
		fmt.Fprintf(os.Stderr, "nowcast install: %s\n", err)
		os.Exit(1)
	}

	if !*write {
		// Default to showing rather than doing. settings.json is the
		// user's file and this is their machine's behaviour on every
		// turn; changing it should be a thing they asked for twice.
		fmt.Printf("target: %s\n\n", path)
		fmt.Println("nowcast install --write would merge these hooks:")
		for _, h := range hookWiring(exe) {
			fmt.Printf("  %-14s  %s\n", h.Event, h.Command)
		}
		fmt.Println("\nRe-run with --write to apply (the existing file is backed up first).")
		return
	}

	changed, backup, err := mergeSettings(path, exe)
	if err != nil {
		fmt.Fprintf(os.Stderr, "nowcast install: %s\n", err)
		os.Exit(1)
	}
	if backup != "" {
		fmt.Printf("backup: %s\n", backup)
	}
	if changed == 0 {
		fmt.Printf("%s: already wired, nothing to do\n", path)
	} else {
		fmt.Printf("%s: %d hook(s) added\n", path, changed)
	}
	fmt.Println("\nHooks load at session start — restart Claude Code, then `nowcast status`")
	fmt.Println("to confirm a watcher is actually up. Wired is not the same as running.")
}

func cmdUninstall(args []string) {
	fl := flag.NewFlagSet("uninstall", flag.ContinueOnError)
	fl.SetOutput(os.Stderr)
	project := fl.Bool("project", false, "operate on ./.claude/settings.json")
	keepState := fl.Bool("keep-state", false, "keep session state under the state dir")
	if err := fl.Parse(args); err != nil {
		os.Exit(2)
	}

	path, err := settingsPath(*project)
	if err != nil {
		fmt.Fprintf(os.Stderr, "nowcast uninstall: %s\n", err)
		os.Exit(1)
	}

	removed, backup, err := unmergeSettings(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "nowcast uninstall: %s\n", err)
		os.Exit(1)
	}
	if backup != "" {
		fmt.Printf("backup: %s\n", backup)
	}
	fmt.Printf("%s: %d hook(s) removed\n", path, removed)

	cmdStop([]string{"--all"})

	if !*keepState {
		if root, err := session.Root(); err == nil {
			if err := os.RemoveAll(root); err == nil {
				fmt.Printf("state: %s removed\n", root)
			}
		}
	}
}

func settingsPath(project bool) (string, error) {
	if project {
		cwd, err := os.Getwd()
		if err != nil {
			return "", err
		}
		return filepath.Join(cwd, ".claude", "settings.json"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".claude", "settings.json"), nil
}

// mergeSettings adds nowcast's hooks to settings.json, preserving
// everything else in the file. It returns how many hooks it actually
// added, so a re-run can say "already wired" rather than implying work
// happened.
func mergeSettings(path, exe string) (added int, backup string, err error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return 0, "", err
	}

	// Preserve the existing file's mode. settings.json can hold MCP env
	// values; if the user wrote it 0600 we must not widen it on rewrite.
	var mode os.FileMode = 0o600
	var settings map[string]any

	data, readErr := os.ReadFile(path)
	switch {
	case readErr == nil:
		if info, statErr := os.Stat(path); statErr == nil {
			mode = info.Mode().Perm()
		}
		backup = path + ".nowcast-backup-" + time.Now().Format("20060102-150405")
		if err := os.WriteFile(backup, data, mode); err != nil {
			return 0, "", fmt.Errorf("backup: %w", err)
		}
		if err := json.Unmarshal(data, &settings); err != nil {
			return 0, backup, fmt.Errorf("%s is not valid JSON: %w", path, err)
		}
	case errors.Is(readErr, os.ErrNotExist):
		settings = map[string]any{}
	default:
		return 0, "", readErr
	}
	if settings == nil {
		settings = map[string]any{}
	}

	hooks, _ := settings["hooks"].(map[string]any)
	if hooks == nil {
		hooks = map[string]any{}
	}
	for _, h := range hookWiring(exe) {
		if addHook(hooks, h.Event, h.Command) {
			added++
		}
	}
	settings["hooks"] = hooks

	out, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return 0, backup, err
	}
	return added, backup, os.WriteFile(path, append(out, '\n'), mode)
}

// addHook appends one hook entry unless the identical command is already
// registered for that event. Reports whether it added anything.
func addHook(hooks map[string]any, event, cmd string) bool {
	existing, _ := hooks[event].([]any)
	for _, entry := range existing {
		em, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		inner, _ := em["hooks"].([]any)
		for _, h := range inner {
			hm, ok := h.(map[string]any)
			if !ok {
				continue
			}
			if c, _ := hm["command"].(string); c == cmd {
				return false
			}
		}
	}
	hooks[event] = append(existing, map[string]any{
		"matcher": "",
		"hooks": []any{
			map[string]any{"type": "command", "command": cmd},
		},
	})
	return true
}

// unmergeSettings strips nowcast's hooks, leaving every other entry —
// including hooks the user added by hand — untouched.
func unmergeSettings(path string) (removed int, backup string, err error) {
	data, readErr := os.ReadFile(path)
	if errors.Is(readErr, os.ErrNotExist) {
		return 0, "", nil
	}
	if readErr != nil {
		return 0, "", readErr
	}

	var mode os.FileMode = 0o600
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	}

	var settings map[string]any
	if err := json.Unmarshal(data, &settings); err != nil {
		return 0, "", fmt.Errorf("%s is not valid JSON: %w", path, err)
	}

	backup = path + ".nowcast-backup-" + time.Now().Format("20060102-150405")
	if err := os.WriteFile(backup, data, mode); err != nil {
		return 0, "", fmt.Errorf("backup: %w", err)
	}

	hooks, _ := settings["hooks"].(map[string]any)
	for event, val := range hooks {
		list, ok := val.([]any)
		if !ok {
			continue
		}
		kept := make([]any, 0, len(list))
		for _, entry := range list {
			em, ok := entry.(map[string]any)
			if !ok {
				kept = append(kept, entry)
				continue
			}
			inner, _ := em["hooks"].([]any)
			keptInner := make([]any, 0, len(inner))
			for _, h := range inner {
				hm, ok := h.(map[string]any)
				if !ok {
					keptInner = append(keptInner, h)
					continue
				}
				if c, _ := hm["command"].(string); isNowcastCmd(c) {
					removed++
					continue
				}
				keptInner = append(keptInner, h)
			}
			if len(keptInner) == 0 {
				continue
			}
			em["hooks"] = keptInner
			kept = append(kept, em)
		}
		if len(kept) == 0 {
			delete(hooks, event)
		} else {
			hooks[event] = kept
		}
	}
	if len(hooks) == 0 {
		delete(settings, "hooks")
	} else {
		settings["hooks"] = hooks
	}

	out, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return removed, backup, err
	}
	return removed, backup, os.WriteFile(path, append(out, '\n'), mode)
}

// isNowcastCmd matches a hook command this tool installed, by the binary
// name plus one of its own subcommands. Matching on the name alone would
// catch an unrelated command that merely mentions nowcast in a path.
func isNowcastCmd(cmd string) bool {
	fields := strings.Fields(cmd)
	if len(fields) < 2 {
		return false
	}
	if filepath.Base(fields[0]) != "nowcast" {
		return false
	}
	switch fields[1] {
	case "start", "bump", "busy", "watch":
		return true
	}
	return false
}
