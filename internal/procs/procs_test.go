package procs

import "testing"

func TestProcName(t *testing.T) {
	cases := map[string]string{
		// Linux /proc/<pid>/stat gives a bare name already.
		"claude": "claude",
		"bash":   "bash",
		// darwin `ps -o comm=` gives a full path.
		"/bin/zsh":                  "zsh",
		"/usr/local/bin/claude":     "claude",
		"/Applications/Foo.app/foo": "foo",
		"  /bin/sh  ":               "sh",
		// Login shells are reported with a leading dash.
		"-zsh":       "zsh",
		"/bin/-bash": "bash",
		// Degenerate input must not panic or return a separator.
		"":      "",
		"   ":   "",
		"/":     "",
		"/bin/": "bin",
	}
	for in, want := range cases {
		if got := procName(in); got != want {
			t.Errorf("procName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNormalizeToken(t *testing.T) {
	// `ps -o lstart=` pads the day of month, and the padding is not
	// guaranteed stable between invocations. Two readings of the same
	// process must compare equal, or every poll reports a recycled PID
	// and the watcher exits on a live session.
	padded := "Tue Aug  4 23:03:05 2026"
	unpadded := "Tue Aug 4 23:03:05 2026"
	if normalizeToken(padded) != normalizeToken(unpadded) {
		t.Fatalf("padding difference survived normalization: %q vs %q",
			normalizeToken(padded), normalizeToken(unpadded))
	}
	if got, want := normalizeToken(padded), "Tue Aug 4 23:03:05 2026"; got != want {
		t.Errorf("normalizeToken(%q) = %q, want %q", padded, got, want)
	}
	if got := normalizeToken("  \n Wed Jan 1 00:00:00 2025 \t "); got != "Wed Jan 1 00:00:00 2025" {
		t.Errorf("surrounding whitespace survived: %q", got)
	}
	if got := normalizeToken(""); got != "" {
		t.Errorf("normalizeToken(\"\") = %q, want empty", got)
	}
}

func TestShellNamesCoverLoginForms(t *testing.T) {
	// procName strips the leading dash before the shellNames lookup, so a
	// login shell must resolve to a name the walk recognizes — otherwise
	// the watcher anchors to the shell and dies when the hook returns.
	for _, comm := range []string{"-bash", "-zsh", "/bin/-sh"} {
		if !shellNames[procName(comm)] {
			t.Errorf("login shell %q resolved to %q, which is not in shellNames", comm, procName(comm))
		}
	}
}

func TestAliveRejectsNonPositivePID(t *testing.T) {
	for _, pid := range []int{0, -1} {
		if Alive(Handle{PID: pid}) {
			t.Errorf("Alive(pid=%d) = true, want false", pid)
		}
	}
}
