//go:build unix

package session

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

// Lock takes an exclusive, non-blocking lock on the session, returning
// ok=false when another process already holds it.
//
// This is what actually guarantees one watcher per session. The
// WatcherRunning() check in the SessionStart hook is only an
// optimization — two hooks firing at once can both pass it, and the
// kernel settles which of the two spawned watchers survives.
//
// The returned file must stay open for the lock to hold; closing it (or
// exiting) releases the lock, so a killed watcher never wedges the
// session against a replacement.
func (d Dir) Lock() (release func(), ok bool, err error) {
	f, err := os.OpenFile(filepath.Join(d.Path, "watcher.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, false, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		// EWOULDBLOCK is the whole point of LOCK_NB: another watcher
		// holds the lock, which is a normal outcome, not a failure.
		// Anything else (EBADF, EINTR, ENOLCK) is a real problem, and
		// reporting it as "someone else has it" would leave the session
		// permanently unwatched with nothing said about why.
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, true, nil
}
