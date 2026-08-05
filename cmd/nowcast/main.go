// Command nowcast warns before an Anthropic prompt-cache TTL lapses on
// an idle Claude Code session, so returning to the session costs a cheap
// cache read instead of a full-context rewrite at the expensive rate.
//
// It is passive and local: it reads timestamps written by its own hooks
// and fires a desktop notification. It never calls the Anthropic API,
// and in particular it does not keep a session warm by sending traffic —
// see docs/DESIGN.md on why that approach was rejected.
//
// All subcommands share one binary so settings.json points at a single
// executable path.
package main

import (
	"fmt"
	"io"
	"os"
	"runtime/debug"

	"github.com/justinstimatze/nowcast/internal/hook"
)

// version is "dev" by default and baked at release time via
//
//	go install -ldflags "-X main.version=$(git describe --tags --always --dirty)" ./cmd/nowcast
//
// The git tag is the single source of truth — there is no hand-maintained
// version constant to drift out of sync. buildVersion() resolves it.
var version = "dev"

// buildVersion reports the binary's version, preferring (in order): a
// release value baked in via -ldflags; the module version when installed
// with `go install …@vX.Y.Z`; the embedded VCS commit (+dirty) for local
// `go build`. Falls back to "dev" when none is available (e.g. a tarball
// build outside a git tree).
func buildVersion() string {
	if version != "dev" {
		return version
	}
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return version
	}
	if v := bi.Main.Version; v != "" && v != "(devel)" {
		return v
	}
	var rev, dirty string
	for _, s := range bi.Settings {
		switch s.Key {
		case "vcs.revision":
			if len(s.Value) >= 12 {
				rev = s.Value[:12]
			} else {
				rev = s.Value
			}
		case "vcs.modified":
			if s.Value == "true" {
				dirty = "-dirty"
			}
		}
	}
	if rev != "" {
		return rev + dirty
	}
	return version
}

func main() {
	if len(os.Args) < 2 {
		usage(os.Stderr)
		os.Exit(1)
	}
	args := os.Args[1:]

	switch args[0] {
	// Hooks — invoked by Claude Code via settings.json, never by hand.
	// Each runs under Guard so a bug here can never fail a tool call.
	case "bump":
		hook.Guard("bump", cmdBump)
	case "busy":
		hook.Guard("busy", cmdBusy)
	case "start":
		hook.Guard("start", func() { cmdStart(args[1:]) })

	// The detached watcher, spawned by `start`.
	case "watch":
		cmdWatch(args[1:])

	// User-facing.
	case "status":
		cmdStatus(args[1:])
	case "install":
		cmdInstall(args[1:])
	case "uninstall":
		cmdUninstall(args[1:])
	case "stop":
		cmdStop(args[1:])

	case "version", "--version", "-v":
		fmt.Println(buildVersion())
	case "help", "--help", "-h":
		usage(os.Stdout)
	default:
		fmt.Fprintf(os.Stderr, "nowcast: unknown command %q\n\n", args[0])
		usage(os.Stderr)
		os.Exit(1)
	}
}

func usage(w io.Writer) {
	fmt.Fprint(w, `nowcast — warn before an idle Claude Code session loses its prompt cache

usage: nowcast <command> [flags]

hooks (wired into settings.json by `+"`nowcast install`"+`; not run by hand)
  bump               record activity for the calling session
  busy               mark a turn in flight, so warnings wait for the user
  start              spawn the watcher for the calling session

user commands
  status [--json]    show every known session, its idle time, and its watcher
  install [--write]  print or apply the settings.json hook wiring
  uninstall          remove nowcast's hooks from settings.json
  stop [--all]       stop running watchers
  version            print the version

configuration
  .nowcast.json in the project (nearest wins), or
  ~/.config/nowcast/config.json for a global default.

    {
      "ttlSeconds": 300,      // believed cache TTL for this project
      "leadSeconds": 60,      // warn this long before it lapses
      "pollSeconds": 15,      // watcher check interval
      "enabled": true
    }

  The warning fires at ttlSeconds-leadSeconds of idle time. Raise
  ttlSeconds to 3600 only for a project whose sessions you have actually
  confirmed are on the 1-hour cache tier.
`)
}
