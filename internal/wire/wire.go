// Package wire reads what the API actually did from the session
// transcript, rather than trusting what the config believes.
//
// Every assistant message records a usage block, and the cache fields in
// it settle two questions no configuration can answer: which TTL tier
// this session is currently getting, and whether the prefix survived the
// last gap. Both are observations. Neither costs an API call — the
// transcript is a file Claude Code is already writing.
package wire

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"time"
)

// Tier is the cache lifetime the API granted, read from which
// ephemeral_*_input_tokens field carries the write.
type Tier string

const (
	TierUnknown Tier = ""
	Tier5m      Tier = "5m"
	Tier1h      Tier = "1h"
)

// TTL is the lifetime this tier promises. An unknown tier reports zero,
// which callers must treat as "fall back to config" rather than "expires
// immediately".
func (t Tier) TTL() time.Duration {
	switch t {
	case Tier1h:
		return time.Hour
	case Tier5m:
		return 5 * time.Minute
	}
	return 0
}

// Obs is one API request, as the transcript recorded it.
type Obs struct {
	RequestID string
	At        time.Time
	Model     string
	Read      int // cache_read_input_tokens
	Write     int // cache_creation_input_tokens
	Tier      Tier
}

// Prefix is how much cached context this request was working against —
// what a following request stands to lose.
func (o Obs) Prefix() int { return o.Read + o.Write }

// tailBytes caps how far back a read walks. Transcripts reach hundreds of
// megabytes and a single tool result can be several megabytes on its own,
// so the cap is generous enough to clear one oversized record and still
// find a usage block behind it.
const tailBytes = 4 << 20

// record is the sliver of the transcript's schema this package needs.
// Everything else in the line is left unparsed.
type record struct {
	Timestamp string `json:"timestamp"`
	RequestID string `json:"requestId"`
	UUID      string `json:"uuid"`
	Message   struct {
		Model string `json:"model"`
		Usage struct {
			CacheRead  int `json:"cache_read_input_tokens"`
			CacheWrite int `json:"cache_creation_input_tokens"`
			Creation   struct {
				H1 int `json:"ephemeral_1h_input_tokens"`
				M5 int `json:"ephemeral_5m_input_tokens"`
			} `json:"cache_creation"`
		} `json:"usage"`
	} `json:"message"`
}

var usageKey = []byte(`"usage"`)

// Tail returns up to n of the most recent requests in the transcript,
// oldest first.
//
// The transcript writes one record per content block, all sharing a
// requestId and repeating the same usage numbers, so records are folded
// by request. Counting them raw inflates every total by whatever the
// block-per-message ratio happened to be — which is the mistake that
// makes a first pass over this data read 3x high.
func Tail(path string, n int) ([]Obs, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	size := info.Size()
	start := int64(0)
	if size > tailBytes {
		start = size - tailBytes
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, err
	}
	// A mid-file seek almost certainly lands inside a line; that partial
	// line is not valid JSON and must not be parsed as though it were.
	if start > 0 {
		if i := bytes.IndexByte(data, '\n'); i >= 0 {
			data = data[i+1:]
		}
	}

	var out []Obs
	seen := make(map[string]struct{})
	for _, line := range bytes.Split(data, []byte("\n")) {
		if !bytes.Contains(line, usageKey) {
			continue
		}
		var r record
		if err := json.Unmarshal(line, &r); err != nil {
			continue
		}
		u := r.Message.Usage
		if u.CacheRead == 0 && u.CacheWrite == 0 {
			continue
		}
		id := r.RequestID
		if id == "" {
			id = r.UUID
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}

		at, err := time.Parse(time.RFC3339Nano, r.Timestamp)
		if err != nil {
			continue
		}
		tier := TierUnknown
		switch {
		case u.Creation.H1 > 0:
			tier = Tier1h
		case u.Creation.M5 > 0:
			tier = Tier5m
		}
		out = append(out, Obs{
			RequestID: id,
			At:        at,
			Model:     r.Message.Model,
			Read:      u.CacheRead,
			Write:     u.CacheWrite,
			Tier:      tier,
		})
	}
	if len(out) > n {
		out = out[len(out)-n:]
	}
	return out, nil
}

// LatestTier reports the tier of the most recent request that wrote to
// the cache. Requests that only read carry no tier, so they are skipped
// rather than treated as a change.
func LatestTier(obs []Obs) Tier {
	for i := len(obs) - 1; i >= 0; i-- {
		if obs[i].Tier != TierUnknown {
			return obs[i].Tier
		}
	}
	return TierUnknown
}

// Kind classifies what happened between two consecutive requests.
type Kind string

const (
	// Hit is the ordinary case: the prefix survived and was re-read.
	Hit Kind = "hit"
	// Lapse is a rewrite after a gap longer than the entry's own TTL —
	// the cache expired because nobody touched it in time.
	Lapse Kind = "lapse"
	// Invalidated is a rewrite that happened while the entry was still
	// inside its TTL. Something changed the prefix. No timer prevents
	// this one, which is why it is worth naming separately.
	Invalidated Kind = "invalidated"
)

// Classify decides what happened between prev and cur.
//
// A rewrite is read off the numbers rather than inferred from timing: cur
// dropped most of what prev had cached, and paid to write a comparable
// amount back. The halves are deliberately loose — Claude Code moves its
// cache breakpoints as a conversation grows, so an exact match on the
// prefix size never holds.
func Classify(prev, cur Obs) Kind {
	prefix := prev.Prefix()
	if prefix < 20_000 {
		// Below this the arithmetic is noise: an ordinary incremental
		// write against a small prefix trips every ratio test there is.
		return Hit
	}
	if cur.Read >= prefix/2 || cur.Write < prefix/2 {
		return Hit
	}
	ttl := prev.Tier.TTL()
	if ttl == 0 {
		ttl = 5 * time.Minute
	}
	if cur.At.Sub(prev.At) > ttl {
		return Lapse
	}
	return Invalidated
}
