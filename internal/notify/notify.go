// Package notify fires a single desktop notification. It is deliberately
// the only part of nowcast that reaches outside the process, and it never
// reaches the network.
package notify

import (
	"context"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// timeout bounds a notification command that hangs — a stuck notifier
// must not wedge the watcher's poll loop.
const timeout = 10 * time.Second

// Send delivers title/body using cmd, or the platform default when cmd
// is empty. A configured command receives the title and body as its
// final two arguments, matching notify-send's convention.
func Send(cmd []string, title, body string) error {
	argv, err := resolve(cmd, title, body)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	c := exec.CommandContext(ctx, argv[0], argv[1:]...)
	if out, err := c.CombinedOutput(); err != nil {
		return fmt.Errorf("notify: %s: %w: %s", argv[0], err, strings.TrimSpace(string(out)))
	}
	return nil
}

// resolve builds the full argv for one notification.
func resolve(cmd []string, title, body string) ([]string, error) {
	if len(cmd) > 0 {
		if _, err := exec.LookPath(cmd[0]); err != nil {
			return nil, fmt.Errorf("notify: notifyCommand %q not found: %w", cmd[0], err)
		}
		return append(append([]string{}, cmd...), title, body), nil
	}

	switch runtime.GOOS {
	case "darwin":
		// osascript takes a script rather than title/body arguments, so
		// it cannot go through the append-two-args convention. Escaping
		// is done here rather than by the shell because there is no
		// shell in the exec path.
		if p, err := exec.LookPath("osascript"); err == nil {
			script := fmt.Sprintf("display notification %s with title %s",
				appleQuote(body), appleQuote(title))
			return []string{p, "-e", script}, nil
		}
	default:
		if p, err := exec.LookPath("notify-send"); err == nil {
			// "--" terminates option parsing. The title currently always
			// starts with a literal prefix, so nothing here can begin with
			// a dash today — but the title is built from a directory name
			// the user does not control, and one edit to the format string
			// away, a project directory called "-x" would be parsed as a
			// notify-send flag.
			return []string{p, "--app-name=nowcast", "--urgency=normal",
				"--icon=dialog-information", "--", title, body}, nil
		}
	}
	return nil, fmt.Errorf("notify: no notification program found on %s; "+
		"set notifyCommand in .nowcast.json", runtime.GOOS)
}

// appleQuote renders s as an AppleScript string literal.
//
// Backslash first, so the escapes added below are not themselves escaped.
// The newline cases matter as much as the quote: an AppleScript literal
// cannot span a raw newline, so a directory name containing one would
// produce a syntax error rather than a notification — and a reader
// checking this for injection should be able to see that every character
// with syntactic meaning is accounted for, not just the quote.
func appleQuote(s string) string {
	r := strings.NewReplacer(
		`\`, `\\`,
		`"`, `\"`,
		"\n", `\n`,
		"\r", `\r`,
		"\t", `\t`,
	)
	return `"` + r.Replace(s) + `"`
}

// Available reports whether a notification can be sent at all, so
// `nowcast status` can say that warnings will never arrive rather than
// letting the user find out the expensive way.
func Available(cmd []string) bool {
	_, err := resolve(cmd, "", "")
	return err == nil
}
