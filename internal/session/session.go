// Package session owns nowcast's on-disk state: one directory per
// Claude Code session, holding a last-activity marker and a record of
// the watcher process attached to it.
package session

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/justinstimatze/nowcast/internal/hook"
	"github.com/justinstimatze/nowcast/internal/procs"
)

// Dir is one session's state directory.
type Dir struct {
	Path string
	ID   string
}

// Watcher records the background process attached to a session. It is
// written once at spawn and read by later hook invocations deciding
// whether a watcher is already running.
type Watcher struct {
	Anchor procs.Handle `json:"anchor"`
	PID    int          `json:"pid"`

	// Self identifies the watcher process the same way Anchor identifies
	// the session: PID plus a start-time token. Without it, a record
	// naming a recycled PID both makes a dead session look watched — so
	// no replacement is ever spawned — and turns `nowcast stop` into a
	// SIGTERM aimed at whatever unrelated process inherited the number.
	Self procs.Handle `json:"self"`

	CWD     string    `json:"cwd"`
	Started time.Time `json:"started"`
	WarnAt  int       `json:"warnAtSeconds"`
	TTL     int       `json:"ttlSeconds"`
}

// Handle returns the best available identity for the watcher process,
// falling back to a bare PID for records written before Self existed.
func (w Watcher) Handle() procs.Handle {
	if w.Self.PID > 0 {
		return w.Self
	}
	return procs.Handle{PID: w.PID}
}

const (
	activityFile   = "activity"
	watcherFile    = "watcher.json"
	busyFile       = "busy"
	transcriptFile = "transcript"
)

// SetTranscript records where this session's transcript lives, so a watcher
// spawned before the path was known can pick it up later.
func (d Dir) SetTranscript(path string) error {
	if path == "" {
		return nil
	}
	return os.WriteFile(filepath.Join(d.Path, transcriptFile), []byte(path), 0o600)
}

// Transcript returns the recorded transcript path. ok is false when none has
// been recorded, which leaves the caller on its configured TTL.
func (d Dir) Transcript() (string, bool) {
	data, err := os.ReadFile(filepath.Join(d.Path, transcriptFile))
	if err != nil || len(data) == 0 {
		return "", false
	}
	return string(data), true
}

// Root is the state directory holding every session, honouring
// XDG_STATE_HOME. State lives here rather than in the project because it
// is per-machine, per-session, and worthless to anyone else — a
// `.nowcast/` in the repo would need gitignoring in every project that
// used it.
func Root() (string, error) {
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

// Open returns the state directory for a session ID, creating it if
// needed.
func Open(id string) (Dir, error) {
	root, err := Root()
	if err != nil {
		return Dir{}, err
	}
	clean := sanitize(id)
	path := filepath.Join(root, "sessions", clean)
	if err := os.MkdirAll(path, 0o700); err != nil {
		return Dir{}, err
	}
	return Dir{Path: path, ID: clean}, nil
}

// List returns every session directory currently on disk.
func List() ([]Dir, error) {
	root, err := Root()
	if err != nil {
		return nil, err
	}
	base := filepath.Join(root, "sessions")
	entries, err := os.ReadDir(base)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var dirs []Dir
	for _, e := range entries {
		if e.IsDir() {
			dirs = append(dirs, Dir{Path: filepath.Join(base, e.Name()), ID: e.Name()})
		}
	}
	return dirs, nil
}

// Bump records activity at time t.
//
// The timestamp IS the marker file's mtime rather than its contents:
// there is no value to serialize, so there is nothing for a concurrent
// reader to catch half-written. This runs on every tool call, so it
// stays at one syscall in the common case.
func (d Dir) Bump(t time.Time) error {
	path := filepath.Join(d.Path, activityFile)
	if err := os.Chtimes(path, t, t); err == nil {
		return nil
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Chtimes(path, t, t)
}

// LastActivity reports the moment of the most recent bump. ok is false
// when no bump has been recorded yet, which is the normal state between
// SessionStart and the session's first tool call.
func (d Dir) LastActivity() (t time.Time, ok bool, err error) {
	info, err := os.Stat(filepath.Join(d.Path, activityFile))
	if errors.Is(err, os.ErrNotExist) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, err
	}
	return info.ModTime(), true, nil
}

// SetBusy marks a turn as in flight.
//
// While the marker is present the session cannot act on a warning: Claude
// is working, and anything the user types queues behind the current turn
// instead of refreshing the cache. The cache may well be lapsing — a long
// tool call makes no API requests either — but telling someone about a
// deadline they have no way to meet is noise, so the watcher stays quiet
// until the turn ends.
func (d Dir) SetBusy(t time.Time) error {
	path := filepath.Join(d.Path, busyFile)
	if err := os.Chtimes(path, t, t); err == nil {
		return nil
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Chtimes(path, t, t)
}

// ClearBusy marks the turn as finished. Removing a marker that is not
// there is not an error: Stop fires for turns that never set one.
func (d Dir) ClearBusy() error {
	err := os.Remove(filepath.Join(d.Path, busyFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// Busy reports whether a turn is in flight, and how long it has been.
func (d Dir) Busy() (since time.Time, busy bool) {
	info, err := os.Stat(filepath.Join(d.Path, busyFile))
	if err != nil {
		return time.Time{}, false
	}
	return info.ModTime(), true
}

// WriteWatcher records the watcher attached to this session.
func (d Dir) WriteWatcher(w Watcher) error {
	data, err := json.MarshalIndent(w, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(d.Path, watcherFile)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// ReadWatcher returns the recorded watcher, if any.
func (d Dir) ReadWatcher() (w Watcher, ok bool, err error) {
	data, err := os.ReadFile(filepath.Join(d.Path, watcherFile))
	if errors.Is(err, os.ErrNotExist) {
		return Watcher{}, false, nil
	}
	if err != nil {
		return Watcher{}, false, err
	}
	if err := json.Unmarshal(data, &w); err != nil {
		// A corrupt record must not wedge the session forever: report
		// "no watcher" so the next SessionStart spawns a fresh one and
		// overwrites this file. Returning the error instead would make
		// WatcherRunning() report false anyway, but by a path that also
		// blocks Prune — so recovery is the deliberate behaviour here.
		// It still gets logged; silently eating a corrupt file is how a
		// tool ends up mysteriously idle.
		hook.Logf("session", "corrupt watcher record for %s, ignoring: %s", d.ID, err)
		return Watcher{}, false, nil
	}
	return w, true, nil
}

// ClearWatcher removes the watcher record, so the next SessionStart in
// this session spawns a replacement.
func (d Dir) ClearWatcher() error {
	err := os.Remove(filepath.Join(d.Path, watcherFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// Remove deletes the whole session directory.
func (d Dir) Remove() error { return os.RemoveAll(d.Path) }

// WatcherRunning reports whether a live watcher is already attached.
// A recorded watcher whose process is gone counts as not running.
func (d Dir) WatcherRunning() bool {
	w, ok, err := d.ReadWatcher()
	if err != nil || !ok {
		return false
	}
	return procs.Alive(w.Handle())
}

// sanitize keeps a session ID usable as a single path element. Claude
// Code session IDs are UUIDs, so this is a guard against a malformed or
// absent ID rather than a routine transformation.
func sanitize(id string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return "unknown"
	}
	var b strings.Builder
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	out := b.String()
	if len(out) > 128 {
		out = out[:128]
	}
	return out
}

// Prune removes session directories whose watcher is gone and whose last
// activity is older than maxAge, so state does not accumulate one
// directory per session forever.
func Prune(maxAge time.Duration, now time.Time) (int, error) {
	dirs, err := List()
	if err != nil {
		return 0, err
	}
	removed := 0
	for _, d := range dirs {
		if d.WatcherRunning() {
			continue
		}
		last, ok, err := d.LastActivity()
		if err != nil {
			continue
		}
		if ok && now.Sub(last) < maxAge {
			continue
		}
		if !ok {
			// Never bumped. Fall back to the directory's own mtime so a
			// session that died before its first tool call still ages out.
			info, statErr := os.Stat(d.Path)
			if statErr != nil || now.Sub(info.ModTime()) < maxAge {
				continue
			}
		}
		if err := d.Remove(); err == nil {
			removed++
		}
	}
	return removed, nil
}

// HookInput is the subset of Claude Code's hook stdin payload that
// nowcast reads. Every field is optional — the hook must never fail a
// tool call because a payload shape changed.
type HookInput struct {
	SessionID string `json:"session_id"`
	CWD       string `json:"cwd"`
	Event     string `json:"hook_event_name"`

	// TranscriptPath is the session's JSONL. Claude Code supplies it on
	// every hook, and it is the only way to learn which cache tier this
	// session is actually getting rather than which one the config guesses.
	TranscriptPath string `json:"transcript_path"`
}

// ReadHookInput parses a hook payload, capped so a malformed or hostile
// stdin cannot make the hook allocate without bound.
func ReadHookInput(r interface{ Read([]byte) (int, error) }) HookInput {
	var in HookInput
	const maxBytes = 1 << 20
	buf := make([]byte, 0, 4096)
	tmp := make([]byte, 4096)
	for len(buf) < maxBytes {
		n, err := r.Read(tmp)
		buf = append(buf, tmp[:n]...)
		if err != nil {
			break
		}
	}
	_ = json.Unmarshal(buf, &in)
	if in.SessionID == "" {
		in.SessionID = os.Getenv("CLAUDE_SESSION_ID")
	}
	if in.CWD == "" {
		in.CWD, _ = os.Getwd()
	}
	return in
}

// Label is a short human name for a session, used in notification text.
func (w Watcher) Label() string {
	if w.CWD == "" {
		return "claude"
	}
	return filepath.Base(w.CWD)
}

// String renders a duration as a compact "4m0s"-style value.
func Short(d time.Duration) string {
	d = d.Round(time.Second)
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	return fmt.Sprintf("%dm%ds", int(d.Minutes()), int(d.Seconds())%60)
}
