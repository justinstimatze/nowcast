package wire

import "strings"

// Cache pricing is a set of multipliers on a model's base input rate, so
// one number per model covers all three cases.
//
//	read          0.10x   a hit, and a refresh, cost the same either tier
//	write, 5m     1.25x
//	write, 1h     2.00x
//
// A read costs the same whichever tier wrote the entry — the premium for
// the long tier is paid entirely on the write.
const (
	readMult   = 0.10
	write5m    = 1.25
	write1h    = 2.00
	perMillion = 1_000_000.0
)

// baseInput is $/MTok of ordinary input, keyed by the distinguishing part
// of the model id. Matched as a substring so dated and vendor-prefixed
// ids (claude-opus-5-20260401, us.anthropic.claude-opus-5-v1) resolve to
// the same row.
//
// A model absent from this table prices at zero rather than guessing.
// Reporting "$0.00 wasted" for an unrecognised model is a visibly wrong
// number that gets fixed; a plausible one invented from the nearest
// neighbour is a wrong number that survives.
var baseInput = []struct {
	match string
	rate  float64
}{
	{"fable-5", 10.00},
	{"mythos-5", 10.00},
	{"opus-5", 5.00},
	{"opus-4-8", 5.00},
	{"opus-4-7", 5.00},
	{"opus-4-6", 5.00},
	{"sonnet-5", 3.00},
	{"sonnet-4-6", 3.00},
	{"haiku-4-5", 1.00},
}

func rateFor(model string) float64 {
	m := strings.ToLower(model)
	for _, row := range baseInput {
		if strings.Contains(m, row.match) {
			return row.rate
		}
	}
	return 0
}

// Known reports whether pricing exists for this model, so a caller can
// say nothing about cost rather than say zero.
func Known(model string) bool { return rateFor(model) > 0 }

// ExcessUSD is what a rewrite cost beyond what reading the same tokens
// would have cost. It is the number the user could have kept.
func ExcessUSD(o Obs) float64 {
	base := rateFor(o.Model)
	if base == 0 {
		return 0
	}
	mult := write5m
	if o.Tier == Tier1h {
		mult = write1h
	}
	return float64(o.Write) * base * (mult - readMult) / perMillion
}
