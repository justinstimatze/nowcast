# Contributing

## Build and check

```
make check    # gofmt, go vet, go test ./...
make build    # ./nowcast with the version baked in
make install  # into $GOBIN
```

CI additionally runs `go test -race`, `golangci-lint`, and the two shell
integration tests below. Run them locally before opening a PR:

```
scripts/smoke.sh   # install/uninstall cycle against a throwaway HOME
scripts/paces.sh   # hook pipeline: start -> bump -> warn -> re-arm -> stop
```

Both scripts run against `mktemp -d` HOMEs and state dirs, so your real
Claude Code config is never read or written. No network calls either.

## Versioning

The git tag is the single source of truth. There is no version constant to
edit — `main.version` is set by `-ldflags` at build time and falls back to
the embedded VCS revision. `make version` prints what a build would stamp.

Release by tagging: `git tag v0.2.0 && git push --tags` runs goreleaser.

## Things worth knowing before you change something

**The hook path runs on every tool call.** `nowcast bump` is one stdin
read, one path join, and one `utimensat`. Adding work there is a cost the
user pays hundreds of times a session; adding it to `start` (once per
session) is free by comparison.

**A late warning is worse than no warning.** The whole tool is a promise
that you will hear about the cliff *before* you go over it. Any change
that widens the gap between "threshold crossed" and "notification shown"
is a correctness change and should be reviewed as one. The `pollSeconds <
leadSeconds` check in `internal/config` exists to make that invariant
non-negotiable; do not relax it.

**Nothing derived from the conversation may be written to disk.** The
hooks read `session_id` and `cwd` from their stdin payload and discard the
rest. `SECURITY.md` states this as a guarantee, so the current
implementation is holding a promise rather than happening to behave.

**No network calls, ever.** Not for telemetry, not for update checks, and
specifically not to keep a cache warm. See `WHAT_DIDNT_WORK.md`.

**No third-party dependencies.** `go.mod` has no `require` block and
should stay that way. If you need something from `golang.org/x`, make the
case in the PR first.

## Tests

Prefer a test that would have caught the bug over a test that describes
the function. The existing suite leans that way. A bad `pollSeconds`
has to be rejected *with an explanation of the consequence it
prevents*. A second `install` has to add nothing. Another tool's hooks have
to survive an `uninstall`.
