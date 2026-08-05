// Package hook is the shared runtime for nowcast's Claude Code hooks and
// for the detached watcher: a panic guard and a rotating log.
//
// The log is not a debugging nicety here. The watcher is spawned with
// stdout and stderr set to nil, so anything it writes to stderr is
// discarded — a notifier that fails every time would otherwise be
// indistinguishable from a session that never went idle, and the tool
// would look like it was working while warning nobody.
package hook

import (
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Guard wraps a hook entry point so a panic inside fn is logged and the
// process still exits 0. A hook that crashes with a nonzero exit is
// worse than one that silently no-ops: the first can interfere with the
// user's turn, the second only loses a warning.
func Guard(name string, fn func()) {
	defer func() {
		if r := recover(); r != nil {
			Logf(name, "PANIC %v", r)
		}
		os.Exit(0)
	}()
	fn()
}

// LogPath returns the log file, creating its directory.
func LogPath() (string, error) {
	dir, err := logDir()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return filepath.Join(dir, "nowcast.log"), nil
}

func logDir() (string, error) {
	if v := os.Getenv("NOWCAST_STATE_DIR"); v != "" {
		return v, nil
	}
	if v := os.Getenv("XDG_STATE_HOME"); v != "" {
		return filepath.Join(v, "nowcast"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "state", "nowcast"), nil
}

// maxLogSize triggers rotation: past this, the log moves to
// nowcast.log.1 and the previous .1 is discarded. Bounded at 2 MB across
// two segments — this log records failures, not activity, so anything
// approaching the cap is itself the signal.
const maxLogSize = 2 * 1024 * 1024

// Logf appends one line. Every failure path is silent by design: logging
// is the last thing that should be able to break a hook.
func Logf(name, format string, args ...any) {
	path, err := LogPath()
	if err != nil {
		return
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s [%s] %s\n",
		time.Now().UTC().Format(time.RFC3339),
		name,
		fmt.Sprintf(format, args...),
	)
	if stat, err := f.Stat(); err == nil && stat.Size() > maxLogSize {
		_ = os.Rename(path, path+".1")
	}
}
