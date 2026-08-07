package wire

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A transcript line, trimmed to the fields wire reads. The repeated
// requestId on the first two is the shape that matters: Claude Code writes
// one record per content block, all carrying the same usage numbers, so
// counting records instead of requests inflates every total.
const fixture = `
{"timestamp":"2026-08-07T10:00:00.000Z","requestId":"req_a","message":{"model":"claude-opus-5","usage":{"cache_read_input_tokens":0,"cache_creation_input_tokens":40000,"cache_creation":{"ephemeral_1h_input_tokens":40000,"ephemeral_5m_input_tokens":0}}}}
{"timestamp":"2026-08-07T10:00:01.000Z","requestId":"req_a","message":{"model":"claude-opus-5","usage":{"cache_read_input_tokens":0,"cache_creation_input_tokens":40000,"cache_creation":{"ephemeral_1h_input_tokens":40000,"ephemeral_5m_input_tokens":0}}}}
{"timestamp":"2026-08-07T10:01:00.000Z","requestId":"req_b","message":{"model":"claude-opus-5","usage":{"cache_read_input_tokens":40000,"cache_creation_input_tokens":900,"cache_creation":{"ephemeral_1h_input_tokens":900,"ephemeral_5m_input_tokens":0}}}}
{"type":"user","timestamp":"2026-08-07T10:01:30.000Z","message":{"content":"no usage here"}}
{"timestamp":"2026-08-07T10:05:00.000Z","requestId":"req_c","message":{"model":"claude-opus-5","usage":{"cache_read_input_tokens":900,"cache_creation_input_tokens":41000,"cache_creation":{"ephemeral_1h_input_tokens":0,"ephemeral_5m_input_tokens":41000}}}}
`

func write(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "session.jsonl")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestTailFoldsRecordsByRequest(t *testing.T) {
	obs, err := Tail(write(t, fixture), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(obs) != 3 {
		t.Fatalf("got %d observations, want 3 — records must fold by requestId", len(obs))
	}
	if obs[0].RequestID != "req_a" || obs[2].RequestID != "req_c" {
		t.Fatalf("order wrong: %s .. %s", obs[0].RequestID, obs[2].RequestID)
	}
	if obs[0].Prefix() != 40000 {
		t.Errorf("Prefix() = %d, want read+write", obs[0].Prefix())
	}
}

func TestLatestTierReadsTheMostRecentWrite(t *testing.T) {
	obs, err := Tail(write(t, fixture), 10)
	if err != nil {
		t.Fatal(err)
	}
	// The session began on the one-hour tier and ended on the five-minute
	// one. A tier is a per-request fact, not a property of the session, so
	// the newest write is the only one that describes what is live now.
	if got := LatestTier(obs); got != Tier5m {
		t.Fatalf("LatestTier = %q, want 5m", got)
	}
	if got := Tier5m.TTL(); got != 5*time.Minute {
		t.Errorf("Tier5m.TTL() = %s", got)
	}
	if got := TierUnknown.TTL(); got != 0 {
		t.Errorf("an unknown tier must report 0 so callers fall back to config, got %s", got)
	}
}

func TestClassify(t *testing.T) {
	at := func(s string) time.Time {
		v, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	big := Obs{At: at("2026-08-07T10:00:00Z"), Read: 300_000, Write: 1_000, Tier: Tier1h}

	cases := []struct {
		name string
		cur  Obs
		want Kind
	}{
		{
			// The ordinary turn: the prefix was re-read and a small tail added.
			name: "hit",
			cur:  Obs{At: at("2026-08-07T10:00:30Z"), Read: 301_000, Write: 900, Tier: Tier1h},
			want: Hit,
		},
		{
			// Rewrote everything after longer than the tier promises.
			name: "lapse",
			cur:  Obs{At: at("2026-08-07T11:30:00Z"), Read: 20_000, Write: 290_000, Tier: Tier1h},
			want: Lapse,
		},
		{
			// Rewrote everything while the entry was still inside its TTL.
			// This is the two-thirds case, and no timer prevents it.
			name: "invalidated",
			cur:  Obs{At: at("2026-08-07T10:04:00Z"), Read: 20_000, Write: 290_000, Tier: Tier1h},
			want: Invalidated,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Classify(big, tc.cur); got != tc.want {
				t.Errorf("Classify = %q, want %q", got, tc.want)
			}
		})
	}

	// Below the floor the ratios are noise: an ordinary incremental write
	// against a small prefix trips every test there is.
	small := Obs{At: at("2026-08-07T10:00:00Z"), Read: 0, Write: 5_000, Tier: Tier1h}
	next := Obs{At: at("2026-08-07T10:30:00Z"), Read: 0, Write: 6_000, Tier: Tier1h}
	if got := Classify(small, next); got != Hit {
		t.Errorf("a small prefix must not be classified as a rewrite, got %q", got)
	}
}

func TestExcessUSDPricesOnlyKnownModels(t *testing.T) {
	o := Obs{Model: "claude-opus-5", Write: 1_000_000, Tier: Tier1h}
	// 1 MTok written at the 1h rate ($10) against a read at $0.50.
	if got := ExcessUSD(o); got < 9.4 || got > 9.6 {
		t.Errorf("ExcessUSD = %.2f, want ~9.50", got)
	}
	o.Tier = Tier5m
	if got := ExcessUSD(o); got < 5.6 || got > 5.8 {
		t.Errorf("5m ExcessUSD = %.2f, want ~5.75", got)
	}
	// An unpriced model reports zero rather than a plausible invention.
	if got := ExcessUSD(Obs{Model: "some-future-model", Write: 1_000_000}); got != 0 {
		t.Errorf("unknown model priced at %.2f, want 0", got)
	}
	if Known("some-future-model") {
		t.Error("Known must be false for an unpriced model")
	}
}

func TestTailOnAMissingFile(t *testing.T) {
	if _, err := Tail(filepath.Join(t.TempDir(), "nope.jsonl"), 5); err == nil {
		t.Fatal("want an error for a missing transcript")
	}
}
