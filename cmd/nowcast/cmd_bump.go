package main

import (
	"os"
	"time"

	"github.com/justinstimatze/nowcast/internal/session"
)

// cmdBump records that the session is alive right now. It is wired to
// PostToolUse and Stop: PostToolUse keeps a long-running turn from
// looking idle, and Stop marks the moment the idle clock actually starts.
//
// This runs on every tool call, so it does the least possible work — read
// stdin, resolve one path, touch one file — and reports nothing on
// success.
func cmdBump() {
	in := session.ReadHookInput(os.Stdin)
	dir, err := session.Open(in.SessionID)
	if err != nil {
		return
	}
	_ = dir.Bump(time.Now())

	// Stop is the end of a turn. Clearing here rather than in a hook of
	// its own means the marker cannot outlive the turn that set it even
	// if UserPromptSubmit fired and Stop is the only other hook wired.
	if in.Event == "Stop" {
		_ = dir.ClearBusy()
	}
}

// cmdBusy is the UserPromptSubmit hook. It marks a turn as in flight so
// the watcher holds its warning until the user can act on one.
func cmdBusy() {
	in := session.ReadHookInput(os.Stdin)
	dir, err := session.Open(in.SessionID)
	if err != nil {
		return
	}
	_ = dir.SetTranscript(in.TranscriptPath)
	_ = dir.SetBusy(time.Now())
	_ = dir.Bump(time.Now())
}
