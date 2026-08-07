package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"time"

	"github.com/justinstimatze/nowcast/internal/config"
	"github.com/justinstimatze/nowcast/internal/procs"
	"github.com/justinstimatze/nowcast/internal/session"
)

// pruneAfter is how long a dead session's state directory survives
// before `start` cleans it up. Long enough that a session resumed the
// next morning still finds its own state; short enough that state does
// not grow one directory per session forever.
const pruneAfter = 7 * 24 * time.Hour

// cmdStart is the SessionStart hook. It spawns the detached watcher for
// this session, unless one is already running or config disables it.
func cmdStart(args []string) {
	fl := flag.NewFlagSet("start", flag.ContinueOnError)
	fl.SetOutput(os.Stderr)
	anchorPID := fl.Int("anchor-pid", 0, "anchor the watcher to exactly this process (default: resolved from the parent, walking past any shell)")
	verbose := fl.Bool("v", false, "explain what start decided")
	if err := fl.Parse(args); err != nil {
		return
	}

	in := session.ReadHookInput(os.Stdin)

	cfg, err := config.Load(in.CWD)
	if err != nil {
		// A bad config file is worth saying out loud — the user wrote it
		// on purpose and is otherwise getting silence where they expected
		// a warning. Hook stderr surfaces in Claude Code's transcript.
		fmt.Fprintf(os.Stderr, "nowcast: %s\n", err)
		return
	}
	if !cfg.Enabled {
		if *verbose {
			fmt.Fprintln(os.Stderr, "nowcast: disabled by config")
		}
		return
	}

	dir, err := session.Open(in.SessionID)
	if err != nil {
		return
	}

	// Housekeeping on the cheapest hook that runs once per session.
	if _, err := session.Prune(pruneAfter, time.Now()); err != nil && *verbose {
		fmt.Fprintf(os.Stderr, "nowcast: prune: %s\n", err)
	}

	if dir.WatcherRunning() {
		if *verbose {
			fmt.Fprintln(os.Stderr, "nowcast: watcher already running for this session")
		}
		return
	}
	// A recorded-but-dead watcher would otherwise sit here forever.
	_ = dir.ClearWatcher()

	// Record where the transcript is before the watcher spawns, so its very
	// first poll can already read the tier rather than spending one TTL on
	// the configured guess.
	_ = dir.SetTranscript(in.TranscriptPath)

	// A session that died mid-turn leaves its busy marker behind, and a
	// marker nobody clears suppresses every later warning in silence —
	// the exact failure mode this tool exists to catch. SessionStart is
	// the one moment no turn can be in flight, so it is where a stale
	// marker gets dropped.
	_ = dir.ClearBusy()

	// Start the session's clock now. Without this, a session that is
	// resumed and then left alone has no activity marker at all, and the
	// watcher has nothing to measure from.
	_ = dir.Bump(time.Now())

	// With no flag, walk up past the shell Claude Code may have used to
	// invoke the hook — anchoring to that shell would kill the watcher
	// the moment the hook returns. An explicit --anchor-pid is taken
	// literally.
	anchor := procs.Resolve(os.Getppid())
	if *anchorPID > 0 {
		anchor = procs.At(*anchorPID)
	}

	exe, err := os.Executable()
	if err != nil {
		return
	}

	cmd := exec.Command(exe, "watch",
		"--session", in.SessionID,
		"--cwd", in.CWD,
		"--anchor-pid", strconv.Itoa(anchor.PID),
		"--anchor-token", anchor.Token,
	)
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	cmd.SysProcAttr = detachAttrs()
	if err := cmd.Start(); err != nil {
		if *verbose {
			fmt.Fprintf(os.Stderr, "nowcast: spawn watcher: %s\n", err)
		}
		return
	}
	// Read the PID before releasing — Release() sets it to -1.
	pid := cmd.Process.Pid
	// Release the child so it is not left a zombie when this hook exits.
	_ = cmd.Process.Release()

	if *verbose {
		fmt.Fprintf(os.Stderr, "nowcast: watcher %d up, warns after %s idle (ttl %ds, lead %ds, poll %ds)\n",
			pid, session.Short(time.Duration(cfg.WarnAt())*time.Second),
			cfg.TTL, cfg.Lead, cfg.Poll)
	}
}
