//go:build !unix

package session

// Lock on platforms without flock falls back to the recorded-watcher
// check alone. Double-spawn is then possible under a race; the cost is a
// duplicate notification, not a wedged session.
func (d Dir) Lock() (release func(), ok bool, err error) {
	if d.WatcherRunning() {
		return nil, false, nil
	}
	return func() {}, true, nil
}
