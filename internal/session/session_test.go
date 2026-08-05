package session

import (
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/justinstimatze/nowcast/internal/procs"
)

func isolate(t *testing.T) {
	t.Helper()
	t.Setenv("NOWCAST_STATE_DIR", t.TempDir())
}

func TestBumpRoundTrip(t *testing.T) {
	isolate(t)
	d, err := Open("abc-123")
	if err != nil {
		t.Fatal(err)
	}

	if _, ok, err := d.LastActivity(); err != nil || ok {
		t.Fatalf("a fresh session must report no activity, got ok=%v err=%v", ok, err)
	}

	want := time.Now().Add(-90 * time.Second).Truncate(time.Second)
	if err := d.Bump(want); err != nil {
		t.Fatal(err)
	}
	got, ok, err := d.LastActivity()
	if err != nil || !ok {
		t.Fatalf("after a bump: ok=%v err=%v", ok, err)
	}
	if !got.Truncate(time.Second).Equal(want) {
		t.Fatalf("LastActivity = %v, want %v", got, want)
	}

	// Bump must work on a file that already exists, not only create one.
	later := want.Add(30 * time.Second)
	if err := d.Bump(later); err != nil {
		t.Fatal(err)
	}
	got, _, _ = d.LastActivity()
	if !got.Truncate(time.Second).Equal(later) {
		t.Fatalf("second bump did not move the marker: %v", got)
	}
}

func TestWatcherRecordRoundTrip(t *testing.T) {
	isolate(t)
	d, _ := Open("s1")

	if _, ok, _ := d.ReadWatcher(); ok {
		t.Fatal("no watcher should be recorded yet")
	}
	w := Watcher{PID: os.Getpid(), CWD: "/tmp/x", WarnAt: 240, TTL: 300, Started: time.Now()}
	if err := d.WriteWatcher(w); err != nil {
		t.Fatal(err)
	}
	got, ok, err := d.ReadWatcher()
	if err != nil || !ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
	if got.PID != w.PID || got.WarnAt != 240 {
		t.Fatalf("round trip lost fields: %+v", got)
	}
	if !d.WatcherRunning() {
		t.Fatal("a record pointing at this live test process should read as running")
	}

	if err := d.ClearWatcher(); err != nil {
		t.Fatal(err)
	}
	if d.WatcherRunning() {
		t.Fatal("cleared watcher still reads as running")
	}
	// Clearing twice must not error — the watcher's deferred cleanup and
	// a concurrent SessionStart can both reach it.
	if err := d.ClearWatcher(); err != nil {
		t.Fatalf("second clear: %v", err)
	}
}

func TestWatcherHandlePrefersSelfAndFallsBackToPID(t *testing.T) {
	// Self is what makes `nowcast stop` safe to signal and what stops a
	// recycled PID from making a dead session look watched.
	w := Watcher{PID: 111, Self: procs.Handle{PID: 222, Token: "tok"}}
	if got := w.Handle(); got.PID != 222 || got.Token != "tok" {
		t.Errorf("Handle() = %+v, want the Self handle", got)
	}

	// Records written before Self existed carry only a PID. They must
	// still resolve to something usable, or upgrading the binary would
	// orphan every watcher already running.
	old := Watcher{PID: 111}
	if got := old.Handle(); got.PID != 111 || got.Token != "" {
		t.Errorf("Handle() on a pre-Self record = %+v, want a bare PID 111", got)
	}
}

func TestWatcherRunningAcceptsAPreSelfRecord(t *testing.T) {
	// The compat path end to end: a record with no Self, naming this live
	// test process, must read as running.
	isolate(t)
	d, _ := Open("pre-self")
	if err := os.WriteFile(d.Path+"/watcher.json",
		[]byte(`{"pid":`+strconv.Itoa(os.Getpid())+`,"cwd":"/tmp/x"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if !d.WatcherRunning() {
		t.Fatal("a pre-Self record naming a live process should read as running")
	}
}

func TestCorruptWatcherRecordDoesNotWedgeTheSession(t *testing.T) {
	isolate(t)
	d, _ := Open("s2")
	if err := os.WriteFile(d.Path+"/watcher.json", []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := d.ReadWatcher(); err != nil || ok {
		t.Fatalf("corrupt record must read as absent, got ok=%v err=%v", ok, err)
	}
	if d.WatcherRunning() {
		t.Fatal("corrupt record must not block a replacement watcher")
	}
}

func TestLockIsExclusive(t *testing.T) {
	isolate(t)
	d, _ := Open("s3")

	release, ok, err := d.Lock()
	if err != nil || !ok {
		t.Fatalf("first lock: ok=%v err=%v", ok, err)
	}
	defer release()

	// Same process re-locking is not the case that matters (flock is
	// per-open-file-description, so this does exercise a second holder),
	// but it does prove the lock file is doing something.
	if _, ok2, _ := d.Lock(); ok2 {
		t.Fatal("second lock acquired while the first is held")
	}
}

func TestPruneKeepsRecentAndLiveSessions(t *testing.T) {
	isolate(t)
	now := time.Now()

	old, _ := Open("stale")
	_ = old.Bump(now.Add(-30 * 24 * time.Hour))

	recent, _ := Open("recent")
	_ = recent.Bump(now.Add(-time.Hour))

	live, _ := Open("live-but-old")
	_ = live.Bump(now.Add(-30 * 24 * time.Hour))
	_ = live.WriteWatcher(Watcher{PID: os.Getpid()})

	removed, err := Prune(7*24*time.Hour, now)
	if err != nil {
		t.Fatal(err)
	}
	if removed != 1 {
		t.Fatalf("removed %d sessions, want 1", removed)
	}

	dirs, _ := List()
	names := map[string]bool{}
	for _, d := range dirs {
		names[d.ID] = true
	}
	if names["stale"] {
		t.Error("stale session survived prune")
	}
	if !names["recent"] {
		t.Error("recent session was pruned")
	}
	if !names["live-but-old"] {
		t.Error("prune removed a session with a live watcher")
	}
}

func TestSanitize(t *testing.T) {
	cases := map[string]string{
		"":                       "unknown",
		"  ":                     "unknown",
		"a1b2-c3d4":              "a1b2-c3d4",
		"../../etc/passwd":       "______etc_passwd",
		"has space":              "has_space",
		strings.Repeat("x", 300): strings.Repeat("x", 128),
	}
	for in, want := range cases {
		if got := sanitize(in); got != want {
			t.Errorf("sanitize(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestShort(t *testing.T) {
	cases := map[time.Duration]string{
		45 * time.Second:   "45s",
		60 * time.Second:   "1m0s",
		245 * time.Second:  "4m5s",
		3599 * time.Second: "59m59s",
	}
	for d, want := range cases {
		if got := Short(d); got != want {
			t.Errorf("Short(%v) = %q, want %q", d, got, want)
		}
	}
}

func TestReadHookInputFallsBackWhenPayloadIsUnusable(t *testing.T) {
	t.Setenv("CLAUDE_SESSION_ID", "from-env")
	in := ReadHookInput(strings.NewReader("not json at all"))
	if in.SessionID != "from-env" {
		t.Fatalf("SessionID = %q, want the env fallback", in.SessionID)
	}
	if in.CWD == "" {
		t.Fatal("CWD should fall back to the working directory")
	}
}

func TestBusyMarkerRoundTrip(t *testing.T) {
	// A warning during a turn is unactionable: input queues behind the
	// turn instead of refreshing the cache. The watcher reads this marker
	// to decide whether anyone could act on what it is about to say.
	isolate(t)
	d, _ := Open("busy-session")

	if _, busy := d.Busy(); busy {
		t.Fatal("a fresh session should not be busy")
	}

	when := time.Now().Add(-3 * time.Minute).Truncate(time.Second)
	if err := d.SetBusy(when); err != nil {
		t.Fatal(err)
	}
	since, busy := d.Busy()
	if !busy {
		t.Fatal("SetBusy did not take")
	}
	if !since.Truncate(time.Second).Equal(when) {
		t.Errorf("busy since %v, want %v", since, when)
	}

	if err := d.ClearBusy(); err != nil {
		t.Fatal(err)
	}
	if _, busy := d.Busy(); busy {
		t.Fatal("ClearBusy did not take")
	}
	// Stop fires for turns that never set the marker, so clearing an
	// absent one has to be silent.
	if err := d.ClearBusy(); err != nil {
		t.Fatalf("clearing an absent marker: %v", err)
	}
}

func TestSessionStartCanClearAStaleBusyMarker(t *testing.T) {
	// A session killed mid-turn leaves the marker set. Nothing else
	// removes it, so without a clear at SessionStart a resumed session
	// would suppress every warning for the rest of its life and say
	// nothing about why.
	isolate(t)
	d, _ := Open("crashed-mid-turn")
	if err := d.SetBusy(time.Now().Add(-2 * time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, busy := d.Busy(); !busy {
		t.Fatal("setup: marker should be set")
	}
	if err := d.ClearBusy(); err != nil {
		t.Fatal(err)
	}
	if _, busy := d.Busy(); busy {
		t.Fatal("a stale marker survived the clear")
	}
}
