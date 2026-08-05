// Package procs resolves and re-checks the process a watcher is anchored
// to, so a watcher exits with the Claude Code session that spawned it
// instead of lingering as an orphan that warns about a session nobody is
// sitting in.
package procs

import "strings"

// Handle identifies a process durably enough to survive PID reuse.
//
// Token is a platform-specific value that changes if the PID is recycled:
// the process start time, read from /proc/<pid>/stat on Linux and from
// `ps -o lstart=` elsewhere on unix. Where it cannot be read it is empty
// and liveness degrades to a plain signal-0 probe — good enough in
// practice, since a recycled PID would have to land on the exact number
// within one session's lifetime.
type Handle struct {
	PID   int    `json:"pid"`
	Token string `json:"token,omitempty"`
}

// shellNames are process names we walk *through* when looking for the
// session anchor. Claude Code may invoke a hook via `sh -c`, in which
// case the hook's immediate parent is a shell that exits the moment the
// hook returns — anchoring to it would kill the watcher instantly.
var shellNames = map[string]bool{
	"sh": true, "bash": true, "zsh": true, "dash": true,
	"fish": true, "ksh": true, "env": true,
}

// maxHops bounds the walk toward the session process. Four is enough for
// the shapes seen in practice (hook -> sh -> claude) with room to spare,
// and stops a pathological ancestry from walking us to PID 1 — anchoring
// to init would mean the watcher never exits.
const maxHops = 4

// procName reduces a command field to a bare executable name. Linux's
// /proc/<pid>/stat already gives one; darwin's `ps -o comm=` gives a full
// path. Kept platform-neutral so it is testable everywhere, not only on
// the platform that needs it.
func procName(comm string) string {
	comm = strings.TrimSpace(comm)
	if comm == "" {
		return ""
	}
	// A trailing separator would make path.Base return the separator
	// itself rather than a name.
	comm = strings.TrimRight(comm, "/")
	if i := strings.LastIndexByte(comm, '/'); i >= 0 {
		comm = comm[i+1:]
	}
	// Login shells are reported with a leading dash (-zsh).
	return strings.TrimPrefix(comm, "-")
}

// normalizeToken collapses a start-time string to a stable single-spaced
// form. `ps -o lstart=` pads day-of-month with a space ("Aug  4"), and the
// padding is not guaranteed identical between invocations or locales, so
// comparing raw output would report a live process as recycled.
func normalizeToken(raw string) string {
	return strings.Join(strings.Fields(raw), " ")
}
