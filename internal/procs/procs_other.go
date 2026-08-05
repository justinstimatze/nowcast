//go:build !unix

package procs

import "os"

// Resolve on non-unix platforms anchors to the given PID directly.
func Resolve(pid int) Handle { return Handle{PID: pid} }

// At anchors to exactly this PID.
func At(pid int) Handle { return Handle{PID: pid} }

// Alive reports whether the process can still be found. os.FindProcess
// is authoritative on Windows (unlike unix, where it always succeeds).
func Alive(h Handle) bool {
	if h.PID <= 0 {
		return false
	}
	_, err := os.FindProcess(h.PID)
	return err == nil
}
