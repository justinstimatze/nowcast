//go:build linux

package procs

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
)

// Resolve walks up from pid past any intervening shell to the process
// that actually represents the session, and captures a start-time token
// for it. On any failure it falls back to a token-less handle for the
// starting PID, which still gives a usable liveness probe.
func Resolve(pid int) Handle {
	cur := pid
	for hop := 0; hop < maxHops; hop++ {
		name, ppid, token, err := statOf(cur)
		if err != nil {
			break
		}
		if !shellNames[name] {
			return Handle{PID: cur, Token: token}
		}
		if ppid <= 1 {
			// Walking further would anchor us to init, which never
			// exits. Stay on the shell: a watcher that dies early is a
			// missed warning, one anchored to init never dies at all.
			return Handle{PID: cur, Token: token}
		}
		cur = ppid
	}
	if _, _, token, err := statOf(cur); err == nil {
		return Handle{PID: cur, Token: token}
	}
	return Handle{PID: cur}
}

// At anchors to exactly this PID without walking past shells. An
// explicitly supplied PID is a decision by the caller, not a hint to be
// improved on.
func At(pid int) Handle {
	if _, _, token, err := statOf(pid); err == nil {
		return Handle{PID: pid, Token: token}
	}
	return Handle{PID: pid}
}

// Alive reports whether h's process is still running and is still the
// same process — a recycled PID fails the token check.
func Alive(h Handle) bool {
	if h.PID <= 0 {
		return false
	}
	if h.Token != "" {
		_, _, token, err := statOf(h.PID)
		if err != nil {
			return false
		}
		return token == h.Token
	}
	return syscall.Kill(h.PID, 0) == nil
}

// statOf returns the process name, parent PID, and start-time token from
// /proc/<pid>/stat.
//
// The comm field is wrapped in parens and may itself contain spaces and
// parens, so everything up to the LAST ')' is skipped before splitting —
// splitting the whole line on spaces gets this wrong for any process
// whose name contains one.
func statOf(pid int) (name string, ppid int, token string, err error) {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return "", 0, "", err
	}
	line := string(data)
	lp := strings.IndexByte(line, '(')
	rp := strings.LastIndexByte(line, ')')
	if lp < 0 || rp < 0 || rp < lp {
		return "", 0, "", fmt.Errorf("procs: unparseable stat for pid %d", pid)
	}
	name = line[lp+1 : rp]

	// Fields after comm, 1-indexed from the original line: [3]=state,
	// [4]=ppid, [22]=starttime. Relative to this slice they are 0, 1
	// and 19.
	rest := strings.Fields(line[rp+1:])
	if len(rest) < 20 {
		return "", 0, "", fmt.Errorf("procs: short stat for pid %d", pid)
	}
	ppid, err = strconv.Atoi(rest[1])
	if err != nil {
		return "", 0, "", fmt.Errorf("procs: bad ppid for pid %d: %w", pid, err)
	}
	return name, ppid, rest[19], nil
}
