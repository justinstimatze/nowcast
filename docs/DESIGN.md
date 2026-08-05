# Why nowcast works this way

The decisions that aren't obvious from the code, and the measurements behind
them.

## The premise comes from Anthropic's docs

Anthropic documents the mechanism and the prices, and they are the whole
justification for this tool. The prompt cache is a prefix cache with a TTL,
in a 5-minute ephemeral tier and a 1-hour extended tier. A cache read costs
roughly 0.10x base input price; a write costs 1.25x on the 5-minute tier and
2x on the 1-hour tier. Cross the TTL and the accumulated context is rewritten
rather than read.

That is a step function, and the step scales with how much context had
accumulated rather than with how late you were — so the sessions worth
protecting are the long ones you have invested the most in. Nothing here
re-derives that; see Anthropic's prompt-caching documentation.

## What the docs don't tell you

One thing this tool needs is not documented: **which tier a given session is
on, and what determines it.**

Bucketing observed `cache_read_fraction` against gap duration, across session
transcripts, shows the boundary is not where you would assume — and not the
same everywhere. Some sessions hold 92–98% cache-read out to 60 minutes and
crash to roughly 12% past it. Others degrade far earlier, down to 50–65% by
the 5–10 minute mark.

The obvious explanation is that a session inherits a TTL regime when it is
created and keeps it for life, which would tidily explain an old,
continuously resumed session getting 1-hour treatment while a new one does
not.

**That explanation is refuted.** Re-bucketing a single long-lived session by
calendar month rather than by session age shows it behaving differently at
different points in its *own* life: in its creation month, partial and noisy
degradation across the whole 5–60 minute range, fractions wandering around
0.56–0.76 and never cleanly holding; months later, a clean 1-hour cliff at
0.93–0.96 that crashes past 60 minutes. A regime fixed at creation cannot
produce that.

So the variable is calendar time. Session identity does not predict it, and this is also
where the widely repeated claim that Claude Code's default moved from 1 hour
to 5 minutes in March 2026 sits. **That claim is not independently verified
here**, unlike the pricing above; no setting or environment variable
controlling it was found either. Two explanations for the transition remain,
and the transcript data cannot separate them:

1. **Usage tier.** Sessions run on the 1-hour tier and drop to 5 minutes
   under account-wide usage overage, with the transition reflecting overall
   usage settling rather than anything about the session.
2. **Claude Code changed.** The client itself may have started requesting
   the 1-hour tier more reliably, independent of usage tier entirely.

Distinguishing them needs either account-level billing records or a client
changelog covering the transition window, and neither is available here. The
first is the leading explanation, and it is still only that.

None of this changes the default, which targets the 5-minute tier because
that is the cheap mistake. It is why `ttlSeconds` is a knob rather than a
constant: the regime is real, observable, and not something the tool can
determine for you.

## Why warn instead of prevent

A keepalive — a `Stop` hook that injects a cheap, content-free turn to reset
the TTL clock before it expires — would eliminate the cliff rather than warn
about it. Public plugins do exactly this.

It is not built here, and will not be. It spends real inference capacity to
defeat a pricing mechanism and returns zero task value, which is against the
spirit of Anthropic's usage terms whatever the letter says. A tool that
quietly bills an account for nothing is not one worth installing. See
`WHAT_DIDNT_WORK.md`, where this is recorded as a decision rather than a gap.

## Why the thresholds are what they are

Warn a session that turns out to be on the 1-hour tier and the user
dismisses a notification they never needed. Stay quiet on one that turns out
to be on the 5-minute tier and they pay the whole rewrite, having been told
nothing at all. With the regime unresolved (above), the default takes the
first of those and targets 5 minutes.

Expressing the trigger as a lead time — `ttlSeconds - leadSeconds` — keeps
the margin visible in the config file and makes a move to the 1-hour tier a
single edited value.

`pollSeconds` must stay under `leadSeconds`, and config load enforces it.
A warning lands somewhere in `[warnAt, warnAt + pollSeconds]`. At the
originally suggested 60-second poll against a 240-second threshold, the upper
end is 300 seconds — exactly the 5-minute TTL. That configuration produces a
notification that can arrive at or after the event it was meant to precede,
and it looks identical to a working one. The default poll is 15 seconds, and
a configuration that could warn too late is rejected with an error naming the
consequence.

The watcher walks up past shells to find its anchor. Anchoring to
`getppid()` directly is what the original design called for, but if Claude
Code invokes the hook through `sh -c`, that parent is a shell which exits the
moment the hook returns — the watcher would die milliseconds after starting,
and the failure looks exactly like "not installed". `internal/procs` walks up
past known shell names, bounded to four hops, and captures the anchor's start
time so a recycled PID cannot keep a dead session's watcher alive.

The activity timestamp is the marker file's mtime. The writer runs on every
tool call and the reader runs every poll, with no coordination between them,
and a serialized value can be caught half-written where an mtime cannot. It
also drops the write path to a single `utimensat`.

## Prior art

- `yujiachen-y/claude-code-cache-keepalive` — the keepalive approach described
  above, for reference on what is deliberately not built here.
- `wyattjoh/claude-code-notification` — a general desktop-notification hook
  framework for Claude Code events, useful as a reference for the
  notification-firing piece.
- `joeyda3rd/claude-cache-timer` and a related public gist — status-line visual
  countdowns of cache TTL. A complementary idea: ambient awareness rather than
  an active alert.

## Not built

`PreCompact` is a documented Claude Code hook that fires before both manual
and automatic compaction and carries `session_id` and `transcript_path`, with
a matcher distinguishing the two. A future version could warn before an
imminent forced compaction, which is a different event from idle timeout. It
is not implemented.

## Naming

`nowcast` is the meteorology term for short-range "what is imminent"
forecasting, pairing with `hindcast` for retrospective verification.
Collision-checked as clear in the developer-tool namespace. `tideline` was
considered and rejected — `tidepool-org/tideline` is a real, actively
maintained project, a genuine collision rather than noise.
