package main

import (
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/justinstimatze/nowcast/internal/config"
	"github.com/justinstimatze/nowcast/internal/hook"
	"github.com/justinstimatze/nowcast/internal/notify"
	"github.com/justinstimatze/nowcast/internal/procs"
	"github.com/justinstimatze/nowcast/internal/session"
	"github.com/justinstimatze/nowcast/internal/wire"
)

// maxLifetime is a backstop against a watcher whose anchor process
// somehow never dies. Nothing should reach it; it exists so a bug in
// anchor resolution cannot leave a process running for weeks.
const maxLifetime = 30 * 24 * time.Hour

// watch is one session's poll state.
//
// It exists so the loop body can be read a step at a time. Every field below
// changes across polls, and carrying them as locals threaded through the
// loop is what made the sequence — read the wire, re-derive the threshold,
// check the turn, decide — impossible to see at a glance.
type watch struct {
	cfg config.Resolved
	dir session.Dir
	rec session.Watcher

	// observed is the TTL read off the wire, and it outranks the config.
	// ttlSeconds is a belief the user typed months ago; the tier a session
	// is actually granted changes across resume boundaries within one
	// conversation, so no default can be right for long. Zero until the
	// first cache write is seen, which is when the config stands in.
	observed int

	// lastSeen is the newest request already written to the ledger. It is a
	// timestamp rather than a request id because ids carry no order, so
	// comparing them would silently skip or double-count entries.
	lastSeen time.Time

	// warnedFor is the activity timestamp a warning already fired for.
	// Keying off the timestamp rather than a bool means resumed activity
	// clears the warning implicitly, and a second warning can never fire
	// for the same idle stretch.
	warnedFor time.Time

	// blockedFor is the busy-marker timestamp already reported as a turn
	// that outran the TTL, so one long operation is logged once rather
	// than every poll.
	blockedFor time.Time

	foreground bool
}

// ttl is the lifetime this watcher is currently working against.
func (w *watch) ttl() int {
	if w.observed > 0 {
		return w.observed
	}
	return w.cfg.TTL
}

// warnAt is the idle duration at which the warning fires. The poll interval
// is subtracted so leadSeconds is a floor rather than a ceiling.
func (w *watch) warnAt() time.Duration {
	return time.Duration(w.ttl()-w.cfg.Lead-w.cfg.Poll) * time.Second
}

// refresh reads what the API actually did since the last poll: which tier is
// live, and whether the prefix survived. Both come from a file Claude Code is
// already writing, so this costs a tail read and no API call.
func (w *watch) refresh() {
	path, ok := w.dir.Transcript()
	if !ok {
		return
	}
	obs, err := wire.Tail(path, 8)
	if err != nil || len(obs) == 0 {
		return
	}
	if t := wire.LatestTier(obs); t != wire.TierUnknown {
		w.observed = int(t.TTL().Seconds())
	}
	w.lastSeen = w.recordRewrites(obs)
}

// recordRewrites appends a ledger entry for each rewrite not yet recorded,
// and returns the newest request time seen.
//
// The two kinds are kept apart because they have different fixes and only
// one of them is the user's. A lapse is idleness and a warning can prevent
// it. An invalidation happened while the entry was still live, and no timer
// helps, so it is recorded for the pattern rather than raised as an alarm
// nobody can act on.
func (w *watch) recordRewrites(obs []wire.Obs) time.Time {
	newest := w.lastSeen
	for i := 1; i < len(obs); i++ {
		prev, cur := obs[i-1], obs[i]
		if cur.At.After(newest) {
			newest = cur.At
		}
		if !cur.At.After(w.lastSeen) {
			continue
		}
		if kind := wire.Classify(prev, cur); kind != wire.Hit {
			w.appendRewrite(prev, cur, kind)
		}
	}
	return newest
}

func (w *watch) appendRewrite(prev, cur wire.Obs, kind wire.Kind) {
	hook.AppendLedger(hook.LedgerEntry{
		At:         cur.At,
		Session:    w.dir.ID,
		Label:      w.rec.Label(),
		Model:      cur.Model,
		Kind:       string(kind),
		Tier:       string(prev.Tier),
		TTLSeconds: int(prev.Tier.TTL().Seconds()),
		GapSeconds: int(cur.At.Sub(prev.At).Seconds()),
		LostTokens: prev.Prefix(),
		Rewrote:    cur.Write,
		ExcessUSD:  wire.ExcessUSD(cur),
	})
}

// syncRecord keeps the on-disk record matching what this watcher is doing,
// so `status` reports the live threshold rather than the one true at spawn.
func (w *watch) syncRecord() {
	ttl := w.ttl()
	if w.rec.TTL == ttl {
		return
	}
	w.rec.TTL = ttl
	w.rec.WarnAt = ttl - w.cfg.Lead - w.cfg.Poll
	_ = w.dir.WriteWatcher(w.rec)
}

// turnInFlight reports whether a turn is running, and logs the ones that
// outrun the TTL.
//
// While a turn is in flight the user cannot act on a warning: anything they
// type queues behind it. The cache may genuinely be lapsing — a long tool
// call makes no API requests either — but a deadline nobody can meet is
// noise, so this stays quiet in the notification channel and writes to the
// log instead. The cost is sunk by the time anyone reads it; what makes it
// worth recording is the pattern across many turns.
func (w *watch) turnInFlight() bool {
	since, busy := w.dir.Busy()
	if !busy {
		return false
	}
	if since.Equal(w.blockedFor) {
		return true
	}
	if blocked := time.Since(since); blocked > time.Duration(w.ttl())*time.Second {
		w.blockedFor = since
		hook.Logf("watch", "turn blocked %s, past the %ds ttl — cache rewrite on the next request (%s)",
			session.Short(blocked), w.ttl(), w.rec.Label())
	}
	return true
}

// consider fires the warning if this idle stretch has earned one.
func (w *watch) consider(last time.Time) {
	idle := time.Since(last)
	if w.foreground {
		fmt.Fprintf(os.Stderr, "nowcast: idle %s / warn at %s\n",
			session.Short(idle), session.Short(w.warnAt()))
	}
	if idle < w.warnAt() || last.Equal(w.warnedFor) {
		return
	}
	w.warnedFor = last
	w.notify(idle)
}

func (w *watch) notify(idle time.Duration) {
	remaining := max(time.Duration(w.ttl())*time.Second-idle, 0)
	title := fmt.Sprintf("nowcast — %s", w.rec.Label())
	body := fmt.Sprintf("Idle %s. Prompt cache lapses in ~%s; after that the whole context is rewritten at full price.",
		session.Short(idle), session.Short(remaining))

	// A notifier that fails every time looks exactly like a session that
	// never went idle, so a failure must land somewhere findable.
	// `nowcast status` prints the log path.
	if err := notify.Send(w.cfg.NotifyCommand, title, body); err != nil {
		hook.Logf("watch", "notify failed after %s idle: %s", session.Short(idle), err)
		if w.foreground {
			fmt.Fprintf(os.Stderr, "%s\n", err)
		}
		return
	}
	source := "configured"
	if w.observed > 0 {
		source = "measured"
	}
	hook.Logf("watch", "warned %s after %s idle (ttl %ds, %s)",
		w.rec.Label(), session.Short(idle), w.ttl(), source)
}

// cmdWatch is the detached poll loop. It is spawned by `start` and is
// not meant to be run by hand.
func cmdWatch(args []string) {
	fl := flag.NewFlagSet("watch", flag.ContinueOnError)
	fl.SetOutput(os.Stderr)
	sessionID := fl.String("session", "", "session id")
	cwd := fl.String("cwd", "", "session working directory")
	anchorPID := fl.Int("anchor-pid", 0, "exit when this process is gone")
	anchorToken := fl.String("anchor-token", "", "start-time token guarding against PID reuse")
	foreground := fl.Bool("foreground", false, "log each poll to stderr (debugging)")
	if err := fl.Parse(args); err != nil {
		os.Exit(2)
	}

	cfg, err := config.Load(*cwd)
	if err != nil {
		fmt.Fprintf(os.Stderr, "nowcast: %s\n", err)
		os.Exit(1)
	}
	dir, err := session.Open(*sessionID)
	if err != nil {
		os.Exit(1)
	}

	// Exactly one watcher per session, enforced by the kernel. A second
	// one exits here without touching anything the first one owns.
	release, ok, err := dir.Lock()
	if err != nil || !ok {
		return
	}
	defer release()

	anchor := procs.Handle{PID: *anchorPID, Token: *anchorToken}
	w := &watch{
		cfg: cfg,
		dir: dir,
		rec: session.Watcher{
			Anchor:  anchor,
			PID:     os.Getpid(),
			Self:    procs.At(os.Getpid()),
			CWD:     *cwd,
			Started: time.Now(),
			WarnAt:  cfg.WarnAt(),
			TTL:     cfg.TTL,
		},
		foreground: *foreground,
	}
	if err := dir.WriteWatcher(w.rec); err != nil {
		return
	}
	// Leave no record claiming a watcher that has exited — otherwise the
	// next SessionStart trusts it and never spawns a replacement.
	defer func() { _ = dir.ClearWatcher() }()

	// A terminated watcher should clean up after itself the same way a
	// returning one does, so `nowcast stop` leaves no stale record.
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGTERM, syscall.SIGINT)

	ticker := time.NewTicker(time.Duration(cfg.Poll) * time.Second)
	defer ticker.Stop()
	deadline := time.Now().Add(maxLifetime)

	for {
		select {
		case <-sigs:
			return
		case <-ticker.C:
		}
		if !procs.Alive(anchor) || time.Now().After(deadline) {
			return
		}
		w.refresh()
		w.syncRecord()
		if w.turnInFlight() {
			continue
		}
		if last, ok, err := dir.LastActivity(); err == nil && ok {
			w.consider(last)
		}
	}
}
