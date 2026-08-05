//go:build unix

package main

import "syscall"

// detachAttrs puts the watcher in its own session so the SessionStart
// hook can return immediately, and so the watcher survives the shell
// that ran the hook. Setsid covers both process-group and
// controlling-terminal detachment in one flag.
func detachAttrs() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setsid: true}
}
