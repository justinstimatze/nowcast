package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/justinstimatze/nowcast/internal/config"
	"github.com/justinstimatze/nowcast/internal/hook"
	"github.com/justinstimatze/nowcast/internal/notify"
	"github.com/justinstimatze/nowcast/internal/procs"
	"github.com/justinstimatze/nowcast/internal/session"
)

type statusRow struct {
	Session     string `json:"session"`
	CWD         string `json:"cwd,omitempty"`
	IdleSeconds int    `json:"idleSeconds"`
	WarnAt      int    `json:"warnAtSeconds,omitempty"`
	TTL         int    `json:"ttlSeconds,omitempty"`
	WatcherPID  int    `json:"watcherPid,omitempty"`
	WatcherUp   bool   `json:"watcherUp"`
	Busy        bool   `json:"busy"`
	Warned      bool   `json:"warned"`
	Expired     bool   `json:"expired"`
}

// cmdStatus reports what nowcast currently believes about every session
// it has state for. It is the answer to "is this thing actually on?",
// which is a separate question from "is it installed" — hooks can be
// wired and the watcher still not running.
func cmdStatus(args []string) {
	fl := flag.NewFlagSet("status", flag.ContinueOnError)
	fl.SetOutput(os.Stderr)
	asJSON := fl.Bool("json", false, "emit JSON")
	if err := fl.Parse(args); err != nil {
		os.Exit(2)
	}

	dirs, err := session.List()
	if err != nil {
		fmt.Fprintf(os.Stderr, "nowcast: %s\n", err)
		os.Exit(1)
	}

	now := time.Now()
	rows := make([]statusRow, 0, len(dirs))
	for _, d := range dirs {
		w, hasWatcher, _ := d.ReadWatcher()
		last, hasActivity, _ := d.LastActivity()

		row := statusRow{Session: d.ID}
		_, row.Busy = d.Busy()
		if hasActivity {
			row.IdleSeconds = int(now.Sub(last).Seconds())
		} else {
			row.IdleSeconds = -1
		}
		if hasWatcher {
			row.CWD = w.CWD
			row.WarnAt = w.WarnAt
			row.TTL = w.TTL
			row.WatcherPID = w.PID
			row.WatcherUp = procs.Alive(w.Handle())
			row.Warned = hasActivity && row.IdleSeconds >= w.WarnAt
			row.Expired = hasActivity && row.IdleSeconds >= w.TTL
		}
		rows = append(rows, row)
	}

	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(rows)
		return
	}

	cwd, _ := os.Getwd()
	cfg, cfgErr := config.Load(cwd)
	if cfgErr != nil {
		fmt.Printf("config: %s\n", cfgErr)
	} else {
		src := "defaults"
		if n := len(cfg.Sources); n > 0 {
			src = cfg.Sources[n-1]
		}
		// Say "fallback", because it is one. A running watcher reads the
		// tier the API is actually granting and warns against that; this
		// line only describes what happens before the first cache write is
		// seen. Printing it as though it were the operative number is how
		// this tool spent two days warning at 2m45s on hour-long sessions.
		fmt.Printf("config: ttl %ds, lead %ds, poll %ds -> warn after %s idle (%s, fallback until the tier is measured)\n",
			cfg.TTL, cfg.Lead, cfg.Poll,
			session.Short(time.Duration(cfg.WarnAt())*time.Second), src)
		if !cfg.Enabled {
			fmt.Println("        disabled by config — no watcher will start")
		}
		if !notify.Available(cfg.NotifyCommand) {
			fmt.Println("        NO NOTIFIER FOUND — warnings cannot be delivered")
		}
	}
	if path, err := hook.LogPath(); err == nil {
		fmt.Printf("log:    %s\n", path)
	}

	if len(rows) == 0 {
		fmt.Println("\nno sessions tracked yet")
		return
	}

	fmt.Printf("\n%-38s %-8s %-9s %s\n", "SESSION", "IDLE", "WATCHER", "STATE")
	for _, r := range rows {
		idle := "-"
		if r.IdleSeconds >= 0 {
			idle = session.Short(time.Duration(r.IdleSeconds) * time.Second)
		}
		watcher := "down"
		if r.WatcherUp {
			watcher = fmt.Sprintf("up %d", r.WatcherPID)
		}
		state := "ok"
		switch {
		case r.Busy:
			state = "turn in flight"
		case r.Expired:
			state = "cache lapsed"
		case r.Warned:
			state = "warned"
		case !r.WatcherUp:
			state = "unwatched"
		}
		name := r.CWD
		if name == "" {
			name = r.Session
		}
		fmt.Printf("%-38s %-8s %-9s %s\n", truncate(name, 38), idle, watcher, state)
	}
}

// cmdStop terminates running watchers. Useful when changing config,
// which a running watcher does not re-read.
func cmdStop(args []string) {
	fl := flag.NewFlagSet("stop", flag.ContinueOnError)
	fl.SetOutput(os.Stderr)
	all := fl.Bool("all", false, "stop watchers for every session, not just this directory")
	if err := fl.Parse(args); err != nil {
		os.Exit(2)
	}

	cwd, _ := os.Getwd()
	dirs, err := session.List()
	if err != nil {
		fmt.Fprintf(os.Stderr, "nowcast: %s\n", err)
		os.Exit(1)
	}

	stopped := 0
	for _, d := range dirs {
		w, ok, _ := d.ReadWatcher()
		// Alive() on the identity handle is what makes this safe to
		// signal: a record naming a recycled PID fails the start-time
		// comparison and is skipped rather than SIGTERM'd.
		if !ok || !procs.Alive(w.Handle()) {
			continue
		}
		if !*all && w.CWD != cwd {
			continue
		}
		if err := terminate(w.PID); err != nil {
			fmt.Fprintf(os.Stderr, "nowcast: pid %d: %s\n", w.PID, err)
			continue
		}
		stopped++
		fmt.Printf("stopped watcher %d (%s)\n", w.PID, w.CWD)
	}
	if stopped == 0 {
		scope := "this directory"
		if *all {
			scope = "any session"
		}
		fmt.Printf("no running watcher for %s\n", scope)
	}
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	if n <= 1 {
		return s[:n]
	}
	return "…" + s[len(s)-n+1:]
}
