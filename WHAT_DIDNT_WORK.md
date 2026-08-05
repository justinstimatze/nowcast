# What Didn't Work

Approaches that were considered and rejected, with the reason, so nobody
redoes them. Every entry here is a decision that got made. Nothing in
this file is an open defect.

## Keeping the cache warm by sending traffic

**Considered:** a `Stop` hook that injects a cheap, content-free turn
before the TTL lapses, resetting the cache clock. There are public plugins
doing exactly this.

**Why it looked good:** it solves the problem completely rather than
warning about it. No notification to notice, no habit to build — the cliff
simply stops existing.

**Why it was rejected:** it spends real inference capacity to defeat a
pricing mechanism, and produces zero task value in exchange. That is
against the spirit of Anthropic's usage terms whatever the letter says,
and a tool that quietly bills your employer's account for nothing is not a
tool worth installing. The passive notifier keeps the user in the loop and
costs nothing but a notification.

**Status:** will not be implemented. If you want this behaviour, it is not
going to arrive as a flag.

## A 60-second poll interval

**Considered:** polling the activity marker every ~60s against a ~4-minute
threshold.

**Why it looked good:** a background process that wakes once a minute is
obviously cheap, and 60s felt like the natural granularity for something
measured in minutes.

**What was wrong with it:** the warning fires somewhere in
`[warnAt, warnAt + pollInterval]`. With `warnAt = 240s` and a 60s poll,
the upper end of that window is 300s — exactly the 5-minute TTL. A
"warning" that can arrive at or after the event it warns about is the one
failure this tool is not allowed to have, and it would have looked like it
was working: a notification does appear, just sometimes too late to act
on, and you would never know which kind you got.

**Status:** the poll defaults to 15s, and config load rejects any
`pollSeconds >= leadSeconds` rather than accepting it quietly. The error
message names the consequence it prevents, alongside the constraint
itself.

## Storing the activity timestamp as file contents

**Considered:** writing unix nanos into the activity file, the way the
`defn` turn-token hook does.

**Why it looked good:** it is the obvious thing, and it matches an
existing hook in a sibling project.

**What was wrong with it:** the writer runs on every tool call and the
reader runs every poll, with no coordination between them. A serialized
value can be read half-written; an mtime cannot. Using the file's mtime as
the timestamp removes the parse, removes the torn-read window, and drops
the write path to a single `utimensat`.

**Status:** the activity file is empty and always will be. `Bump` only
falls back to creating it when `Chtimes` reports it does not exist.

## Anchoring the watcher to `os.Getppid()` directly

**Considered:** exit when the hook's parent process is gone, as the brief
described.

**What was wrong with it:** if Claude Code invokes the hook through
`sh -c`, the hook's parent is a shell that exits the instant the hook
returns — so the watcher would die a few milliseconds after starting, and
the tool would appear to do nothing at all. The failure is silent and
looks identical to "not installed".

**Status:** `procs.Resolve` walks up past known shell names, bounded to
four hops and stopping short of PID 1, and captures the anchor's start
time so a recycled PID cannot keep a dead session's watcher alive.
`--anchor-pid` overrides the walk when the caller knows better.

## Reading the macOS process start time through sysctl

**Considered:** `KERN_PROC_PID` via `sysctl`, to get the same name / parent
/ start-time triple on darwin that `/proc/<pid>/stat` gives on Linux,
without spawning a process.

**Why it looked good:** it is the native interface, it is what every other
tool uses, and it avoids an `exec` on the watcher's poll path.

**What was wrong with it:** Go's standard `syscall` package on darwin
exposes only `Sysctl(name string) (string, error)` and `SysctlUint32`.
There is no raw-bytes accessor and no `Kinfo_proc` type, so reading the
struct means either `golang.org/x/sys/unix` — which would be this module's
only dependency, for one field — or hand-rolling the `kinfo_proc` memory
layout against `Syscall6`. The second option is offset arithmetic that
cannot be tested from a Linux checkout and breaks silently if the layout
shifts.

**Status:** `ps -p <pid> -o ...` instead — POSIX, no dependency, and the
parsing sits in platform-neutral helpers (`procName`, `normalizeToken`) so
it is unit-tested on Linux instead of only where it runs. `SECURITY.md`
covers what the extra `exec` costs on the poll path.
