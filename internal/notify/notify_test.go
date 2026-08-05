package notify

import (
	"strings"
	"testing"
)

func TestAppleQuoteEscapesEverySyntacticCharacter(t *testing.T) {
	// The title and body are built from a directory basename, which the
	// user does not choose and which may legally contain any byte except
	// NUL and '/'. Every character with meaning inside an AppleScript
	// string literal has to come back escaped, or a crafted directory name
	// closes the literal early.
	cases := map[string]string{
		"plain":     `"plain"`,
		`say "hi"`:  `"say \"hi\""`,
		`back\dir`:  `"back\\dir"`,
		"two\nline": `"two\nline"`,
		"tab\there": `"tab\there"`,
		"cr\rhere":  `"cr\rhere"`,
		// Backslash must be escaped before the quote, or the escape this
		// function adds gets escaped in turn and the literal ends early.
		`trap\"`: `"trap\\\""`,
		"":       `""`,
	}
	for in, want := range cases {
		if got := appleQuote(in); got != want {
			t.Errorf("appleQuote(%q) = %s, want %s", in, got, want)
		}
	}
}

func TestAppleQuoteLeavesNoRawTerminator(t *testing.T) {
	// Property check over the escape set: whatever goes in, the result must
	// contain no unescaped quote and no raw newline between the delimiters.
	hostile := "a\"b\\c\nd\re\tf\"\"\\\\"
	got := appleQuote(hostile)
	inner := got[1 : len(got)-1]
	if strings.Contains(inner, "\n") || strings.Contains(inner, "\r") {
		t.Errorf("raw newline survived: %q", got)
	}
	for i := 0; i < len(inner); i++ {
		if inner[i] != '"' {
			continue
		}
		// A quote is safe only when preceded by an odd number of
		// backslashes; an even number means the backslashes escaped each
		// other and this quote is live.
		back := 0
		for j := i - 1; j >= 0 && inner[j] == '\\'; j-- {
			back++
		}
		if back%2 == 0 {
			t.Errorf("unescaped quote at byte %d of %q", i, got)
		}
	}
}

func TestResolveConfiguredCommandAppendsTitleAndBody(t *testing.T) {
	// A configured notifier must receive title and body as the last two
	// argv entries, never joined into one and never shell-interpreted.
	argv, err := resolve([]string{"true", "--flag"}, "the title", "the body")
	if err != nil {
		t.Fatalf("resolve: %v (is /bin/true present?)", err)
	}
	if len(argv) < 4 {
		t.Fatalf("argv too short: %q", argv)
	}
	if argv[len(argv)-2] != "the title" || argv[len(argv)-1] != "the body" {
		t.Errorf("argv tail = %q, want [... \"the title\" \"the body\"]", argv)
	}
	if argv[1] != "--flag" {
		t.Errorf("configured args dropped: %q", argv)
	}
}

func TestResolveRejectsMissingCommand(t *testing.T) {
	_, err := resolve([]string{"nowcast-no-such-notifier-xyz"}, "t", "b")
	if err == nil {
		t.Fatal("want an error for a notifyCommand that is not on PATH")
	}
	if !strings.Contains(err.Error(), "not found") {
		t.Errorf("error should say the command was not found, got: %v", err)
	}
}

func TestResolveDoesNotMutateCallerSlice(t *testing.T) {
	// resolve appends to the caller's slice; without a copy, a notifier
	// configured once and used every poll would grow its own argv.
	cmd := []string{"true"}
	for i := 0; i < 3; i++ {
		if _, err := resolve(cmd, "t", "b"); err != nil {
			t.Fatal(err)
		}
	}
	if len(cmd) != 1 {
		t.Errorf("caller slice mutated to %q", cmd)
	}
}
