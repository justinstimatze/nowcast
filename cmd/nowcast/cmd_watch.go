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
	rec := session.Watcher{
		Anchor:  anchor,
		PID:     os.Getpid(),
		Self:    procs.At(os.Getpid()),
		CWD:     *cwd,
		Started: time.Now(),
		WarnAt:  cfg.WarnAt(),
		TTL:     cfg.TTL,
	}
	if err := dir.WriteWatcher(rec); err != nil {
		return
	}
	// Leave no record claiming a watcher that has exited — otherwise the
	// next SessionStart trusts it and never spawns a replacement.
	defer func() { _ = dir.ClearWatcher() }()

	// A terminated watcher should clean up after itself the same way a
	// returning one does, so `nowcast stop` leaves no stale record.
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGTERM, syscall.SIGINT)

	poll := time.Duration(cfg.Poll) * time.Second
	deadline := time.Now().Add(maxLifetime)

	// observed is the TTL read off the wire, and it outranks the config.
	// ttlSeconds is a belief the user typed months ago; the tier a session
	// is actually granted changes across resume boundaries within one
	// conversation, so no default can be right for long. Zero until the
	// first cache write is seen, which is when the config stands in.
	observed := 0
	// lastSeen is the newest request already accounted for. It is a
	// timestamp rather than a request id because ids carry no order, so
	// comparing them would silently skip or double-count entries.
	var lastSeen time.Time

	ticker := time.NewTicker(poll)
	defer ticker.Stop()

	// warnedFor is the activity timestamp a warning was already fired
	// for. Re-arming keys off the timestamp rather than a bool so
	// resumed activity clears the warning implicitly, and a second
	// warning can never fire for the same idle stretch.
	var warnedFor time.Time

	// blockedFor is the busy-marker timestamp already reported as a
	// turn that outran the TTL, so one long operation is logged once
	// rather than every poll.
	var blockedFor time.Time

	for {
		select {
		case <-sigs:
			return
		case <-ticker.C:
		}

		if !procs.Alive(anchor) {
			return
		}

		// Read what the API actually did since the last poll: which tier is
		// live, and whether the prefix survived. Both come from a file
		// Claude Code is already writing, so this costs a tail read.
		if path, ok := dir.Transcript(); ok {
			if obs, err := wire.Tail(path, 8); err == nil && len(obs) > 0 {
				if t := wire.LatestTier(obs); t != wire.TierUnknown {
					observed = int(t.TTL().Seconds())
				}
				lastSeen = recordRewrites(obs, lastSeen, rec.Label(), dir.ID)
			}
		}
		ttl := cfg.TTL
		if observed > 0 {
			ttl = observed
		}
		warnAt := time.Duration(ttl-cfg.Lead-cfg.Poll) * time.Second

		// Keep the on-disk record matching what this watcher is actually
		// doing, so `status` reports the live threshold rather than the one
		// that was true at spawn.
		if rec.TTL != ttl {
			rec.TTL = ttl
			rec.WarnAt = ttl - cfg.Lead - cfg.Poll
			_ = dir.WriteWatcher(rec)
		}
		if time.Now().After(deadline) {
			return
		}

		// A turn in flight means the user cannot act on a warning:
		// anything they type queues behind the current turn. The cache
		// may genuinely be lapsing — a long tool call makes no API
		// requests either — but a deadline nobody can meet is noise.
		if since, busy := dir.Busy(); busy {
			blocked := time.Since(since)
			if blocked > time.Duration(ttl)*time.Second && !since.Equal(blockedFor) {
				blockedFor = since
				// Not a notification. The cost is already sunk by the
				// time anyone could read it; what makes it worth
				// recording is the pattern across many turns, which is
				// what tells you an operation wants backgrounding.
				hook.Logf("watch", "turn blocked %s, past the %ds ttl — cache rewrite on the next request (%s)",
					session.Short(blocked), ttl, rec.Label())
			}
			continue
		}

		last, ok, err := dir.LastActivity()
		if err != nil || !ok {
			continue
		}
		idle := time.Since(last)

		if *foreground {
			fmt.Fprintf(os.Stderr, "nowcast: idle %s / warn at %s\n",
				session.Short(idle), session.Short(warnAt))
		}

		if idle < warnAt {
			continue
		}
		if last.Equal(warnedFor) {
			continue
		}
		warnedFor = last

		remaining := time.Duration(ttl)*time.Second - idle
		if remaining < 0 {
			remaining = 0
		}
		title := fmt.Sprintf("nowcast — %s", rec.Label())
		body := fmt.Sprintf("Idle %s. Prompt cache lapses in ~%s; after that the whole context is rewritten at full price.",
			session.Short(idle), session.Short(remaining))
		// A notifier that fails every time looks exactly like a session
		// that never went idle, so this must land somewhere the user can
		// find it. `nowcast status` prints the log path.
		if err := notify.Send(cfg.NotifyCommand, title, body); err != nil {
			hook.Logf("watch", "notify failed after %s idle: %s", session.Short(idle), err)
			if *foreground {
				fmt.Fprintf(os.Stderr, "%s\n", err)
			}
		} else {
			source := "configured"
			if observed > 0 {
				source = "measured"
			}
			hook.Logf("watch", "warned %s after %s idle (ttl %ds, %s)",
				rec.Label(), session.Short(idle), ttl, source)
		}
	}
}

// recordRewrites appends a ledger entry for each cache rewrite in obs that
// has not been recorded yet, and returns the newest request id seen.
//
// The two kinds are kept apart because they have different fixes and only
// one of them is the user's. A lapse is idleness and a warning can prevent
// it. An invalidation happened while the entry was still live — a known
// Claude Code defect at the time of writing — and no timer helps, so it is
// recorded for the pattern rather than raised as an alarm nobody can act on.
func recordRewrites(obs []wire.Obs, lastSeen time.Time, label, sessionID string) time.Time {
	for i := 1; i < len(obs); i++ {
		prev, cur := obs[i-1], obs[i]
		if !cur.At.After(lastSeen) {
			continue
		}
		kind := wire.Classify(prev, cur)
		if kind == wire.Hit {
			continue
		}
		ttl := prev.Tier.TTL()
		hook.AppendLedger(hook.LedgerEntry{
			At:         cur.At,
			Session:    sessionID,
			Label:      label,
			Model:      cur.Model,
			Kind:       string(kind),
			Tier:       string(prev.Tier),
			TTLSeconds: int(ttl.Seconds()),
			GapSeconds: int(cur.At.Sub(prev.At).Seconds()),
			LostTokens: prev.Prefix(),
			Rewrote:    cur.Write,
			ExcessUSD:  wire.ExcessUSD(cur),
		})
	}
	if n := len(obs); n > 0 && obs[n-1].At.After(lastSeen) {
		return obs[n-1].At
	}
	return lastSeen
}
