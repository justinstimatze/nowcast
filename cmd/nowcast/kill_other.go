//go:build !unix

package main

import "os"

// terminate kills a watcher. Platforms without signals get no graceful
// shutdown, so the stale watcher record is cleaned up by the next
// SessionStart instead of by the watcher itself.
func terminate(pid int) error {
	p, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return p.Kill()
}
