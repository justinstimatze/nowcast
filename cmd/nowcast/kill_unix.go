//go:build unix

package main

import "syscall"

// terminate asks a watcher to shut down. SIGTERM rather than SIGKILL so
// the watcher's deferred cleanup runs and leaves no record claiming a
// live process.
func terminate(pid int) error { return syscall.Kill(pid, syscall.SIGTERM) }
