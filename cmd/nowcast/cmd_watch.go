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

	warnAt := time.Duration(cfg.WarnAt()) * time.Second
	poll := time.Duration(cfg.Poll) * time.Second
	deadline := time.Now().Add(maxLifetime)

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
		if time.Now().After(deadline) {
			return
		}

		// A turn in flight means the user cannot act on a warning:
		// anything they type queues behind the current turn. The cache
		// may genuinely be lapsing — a long tool call makes no API
		// requests either — but a deadline nobody can meet is noise.
		if since, busy := dir.Busy(); busy {
			blocked := time.Since(since)
			if blocked > time.Duration(cfg.TTL)*time.Second && !since.Equal(blockedFor) {
				blockedFor = since
				// Not a notification. The cost is already sunk by the
				// time anyone could read it; what makes it worth
				// recording is the pattern across many turns, which is
				// what tells you an operation wants backgrounding.
				hook.Logf("watch", "turn blocked %s, past the %ds ttl — cache rewrite on the next request (%s)",
					session.Short(blocked), cfg.TTL, rec.Label())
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

		remaining := time.Duration(cfg.TTL)*time.Second - idle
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
			hook.Logf("watch", "warned %s after %s idle (ttl %ds)", rec.Label(), session.Short(idle), cfg.TTL)
		}
	}
}
