//go:build unix && !linux

package procs

import (
	"context"
	"errors"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// errShortPS reports a process record that parsed to fewer fields than the
// requested format should produce.
var errShortPS = errors.New("procs: short process record")

// psTimeout bounds a wedged ps. The watcher's poll loop is single-threaded,
// so a command that never returns would stall every later check.
const psTimeout = 5 * time.Second

// Resolve walks up from pid past any intervening shell to the process that
// represents the session, and captures a start-time token for it.
//
// Darwin and the BSDs have no /proc. The start time is available through
// sysctl's KERN_PROC_PID, but Go's standard syscall package exposes only
// string-valued Sysctl on these platforms — reading the kinfo_proc struct
// needs golang.org/x/sys/unix, and this module has no dependencies. ps is
// POSIX, ships everywhere this build tag applies, and gives all three
// fields.
func Resolve(pid int) Handle {
	cur := pid
	for hop := 0; hop < maxHops; hop++ {
		name, ppid, token, err := psOf(cur)
		if err != nil {
			break
		}
		if !shellNames[name] {
			return Handle{PID: cur, Token: token}
		}
		if ppid <= 1 {
			// Walking further would anchor to init, which never exits.
			return Handle{PID: cur, Token: token}
		}
		cur = ppid
	}
	if _, _, token, err := psOf(cur); err == nil {
		return Handle{PID: cur, Token: token}
	}
	// ps unavailable or unparseable: a token-less handle still gives a
	// usable signal-0 liveness probe, just without PID-reuse protection.
	return Handle{PID: cur}
}

// At anchors to exactly this PID without walking past shells. An explicitly
// supplied PID is a decision by the caller, not a hint to be improved on.
func At(pid int) Handle {
	if _, _, token, err := psOf(pid); err == nil {
		return Handle{PID: pid, Token: token}
	}
	return Handle{PID: pid}
}

// Alive reports whether h's process is still running and is still the same
// process.
//
// The cheap probe runs first: if signal 0 fails the process is gone and
// there is nothing to compare against, which is the path taken every poll
// after a session ends. Only a live PID costs a ps.
func Alive(h Handle) bool {
	if h.PID <= 0 {
		return false
	}
	if syscall.Kill(h.PID, 0) != nil {
		return false
	}
	if h.Token == "" {
		return true
	}
	_, _, token, err := psOf(h.PID)
	if err != nil {
		// ps failed on a process signal 0 says exists. Trust the cheaper
		// probe rather than killing a watcher over a transient exec error.
		return true
	}
	return token == h.Token
}

// psOf returns the process name, parent PID, and start-time token for pid.
//
// Two invocations rather than one: `ps -o ppid=,comm=,lstart=` puts the
// space-containing lstart in the middle of the record on some ps
// implementations, which makes field splitting ambiguous. Asking for lstart
// alone means the whole line is the value.
func psOf(pid int) (name string, ppid int, token string, err error) {
	fields, err := psFields(pid, "ppid=,comm=")
	if err != nil {
		return "", 0, "", err
	}
	parts := strings.Fields(fields)
	if len(parts) < 2 {
		return "", 0, "", errShortPS
	}
	ppid, err = strconv.Atoi(parts[0])
	if err != nil {
		return "", 0, "", err
	}
	// comm is a path on darwin (/bin/zsh) and a bare name elsewhere.
	name = procName(strings.Join(parts[1:], " "))

	raw, err := psFields(pid, "lstart=")
	if err != nil {
		return "", 0, "", err
	}
	return name, ppid, normalizeToken(raw), nil
}

func psFields(pid int, format string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), psTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ps", "-p", strconv.Itoa(pid), "-o", format).Output()
	if err != nil {
		return "", err
	}
	line := strings.TrimSpace(string(out))
	if line == "" {
		return "", errShortPS
	}
	return line, nil
}
