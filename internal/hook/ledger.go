package hook

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// The ledger records cache rewrites — the moments the accumulated context
// stopped being free. It exists because answering "when am I losing the
// cache, and to what" from raw transcripts means folding several hundred
// thousand records by request id across every project, and getting the
// folding wrong inflates every total. One append-only file of already-
// classified events makes that a single pass over a few thousand lines.
//
// Only rewrites are written. An ordinary cache hit is the overwhelming
// majority of requests and carries no information worth keeping.

// LedgerEntry is one cache rewrite.
type LedgerEntry struct {
	At      time.Time `json:"ts"`
	Session string    `json:"session"`
	Label   string    `json:"label"`
	Model   string    `json:"model,omitempty"`

	// Kind is "lapse" (the entry outlived its TTL untouched) or
	// "invalidated" (it was still live and something changed the prefix).
	// The two have different fixes, so they are never merged.
	Kind string `json:"kind"`

	// Tier is the lifetime the lost entry had been granted, and TTLSeconds
	// is what that tier promised. Both are observed, not configured.
	Tier       string `json:"tier"`
	TTLSeconds int    `json:"ttlSeconds"`

	GapSeconds int `json:"gapSeconds"`
	LostTokens int `json:"lostTokens"`
	Rewrote    int `json:"rewroteTokens"`

	// ExcessUSD is the rewrite's cost above what reading the same tokens
	// would have cost. Zero when the model is not in the price table,
	// which is why Model rides along — an unpriced entry can be repriced
	// later rather than silently counting as free.
	ExcessUSD float64 `json:"excessUSD"`
}

// maxLedgerSize is larger than the message log's cap because this file is
// the analysis substrate rather than a failure record: its whole value is
// having enough history to see a pattern.
const maxLedgerSize = 8 * 1024 * 1024

// LedgerPath is where cache-rewrite events accumulate.
func LedgerPath() (string, error) {
	dir, err := logDir()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return filepath.Join(dir, "ledger.jsonl"), nil
}

// AppendLedger writes one event. Silent on every failure, for the same
// reason Logf is: bookkeeping must not be able to break the watcher.
func AppendLedger(e LedgerEntry) {
	path, err := LedgerPath()
	if err != nil {
		return
	}
	line, err := json.Marshal(e)
	if err != nil {
		return
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer func() { _ = f.Close() }()
	if _, err := f.Write(append(line, '\n')); err != nil {
		return
	}
	if stat, err := f.Stat(); err == nil && stat.Size() > maxLedgerSize {
		_ = os.Rename(path, path+".1")
	}
}
