// Package config loads nowcast's settings from JSON, with a
// project-local file overriding a user-global one.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// Config is the on-disk settings shape. Every field is a pointer so an
// absent key is distinguishable from a zero value and inherits the
// default (or the global file's value) instead of clobbering it.
type Config struct {
	// TTLSeconds is how long the Anthropic prompt cache is believed to
	// hold for this project's sessions. The default 300 matches the
	// 5-minute ephemeral tier that Claude Code has used by default
	// since March 2026. Set 3600 only for a session you have actually
	// confirmed is on the 1-hour regime — guessing wrong in this
	// direction is the expensive mistake.
	TTLSeconds *int `json:"ttlSeconds,omitempty"`

	// LeadSeconds is the guaranteed warning you get before the lapse.
	// It is a floor: the notification lands between LeadSeconds and
	// LeadSeconds+PollSeconds ahead of the TTL, never later.
	LeadSeconds *int `json:"leadSeconds,omitempty"`

	// PollSeconds is the watcher's check interval. It bounds how late a
	// warning can be: the warning lands somewhere in
	// [warnAt, warnAt+PollSeconds], so PollSeconds must stay well under
	// LeadSeconds or the "warning" arrives after the event.
	PollSeconds *int `json:"pollSeconds,omitempty"`

	// NotifyCommand overrides the desktop-notification program. The
	// title is passed as the first argument and the body as the second,
	// matching notify-send's calling convention.
	NotifyCommand []string `json:"notifyCommand,omitempty"`

	// Enabled turns the watcher off without unwiring the hooks.
	Enabled *bool `json:"enabled,omitempty"`
}

// Resolved is a Config with every default applied and every invariant
// checked — the shape the rest of the program actually uses.
type Resolved struct {
	TTL           int
	Lead          int
	Poll          int
	NotifyCommand []string
	Enabled       bool

	// Sources lists the config files that contributed, nearest last.
	Sources []string
}

// WarnAt is the idle duration at which the warning fires.
//
// The poll interval is subtracted so that LeadSeconds is a floor rather
// than a ceiling. A warning is delivered somewhere in
// [WarnAt, WarnAt+Poll], so firing at TTL-Lead would hand the user
// anywhere from Lead down to Lead-Poll seconds of warning, and the
// advertised number would be the one case they never actually get.
// Subtracting Poll here makes the worst delivery land exactly Lead
// seconds before the lapse, and the best one a little earlier.
func (r Resolved) WarnAt() int { return r.TTL - r.Lead - r.Poll }

const (
	DefaultTTLSeconds  = 300
	DefaultLeadSeconds = 120
	DefaultPollSeconds = 15
)

// FileName is the project-local config file, looked for in the session's
// working directory and each parent up to the filesystem root.
const FileName = ".nowcast.json"

// Load resolves config for a session rooted at dir. The user-global file
// is read first, then the nearest project-local file overrides it
// key-by-key. A missing file at either level is not an error; malformed
// JSON is, because silently falling back to defaults would hide a typo
// in the one setting the user cared enough to write down.
func Load(dir string) (Resolved, error) {
	r := Resolved{
		TTL:     DefaultTTLSeconds,
		Lead:    DefaultLeadSeconds,
		Poll:    DefaultPollSeconds,
		Enabled: true,
	}

	for _, path := range candidatePaths(dir) {
		c, ok, err := readFile(path)
		if err != nil {
			return r, err
		}
		if !ok {
			continue
		}
		r.Sources = append(r.Sources, path)
		if c.TTLSeconds != nil {
			r.TTL = *c.TTLSeconds
		}
		if c.LeadSeconds != nil {
			r.Lead = *c.LeadSeconds
		}
		if c.PollSeconds != nil {
			r.Poll = *c.PollSeconds
		}
		if c.NotifyCommand != nil {
			r.NotifyCommand = c.NotifyCommand
		}
		if c.Enabled != nil {
			r.Enabled = *c.Enabled
		}
	}

	return r, r.validate()
}

// validate rejects settings that would make the watcher useless rather
// than merely unusual. Each check names the file that would have to
// change, since the value may have come from either level.
func (r Resolved) validate() error {
	where := "defaults"
	if n := len(r.Sources); n > 0 {
		where = r.Sources[n-1]
	}
	switch {
	case r.TTL <= 0:
		return fmt.Errorf("%s: ttlSeconds must be positive, got %d", where, r.TTL)
	case r.Lead <= 0:
		return fmt.Errorf("%s: leadSeconds must be positive, got %d", where, r.Lead)
	case r.Lead+r.Poll >= r.TTL:
		return fmt.Errorf("%s: leadSeconds (%d) plus pollSeconds (%d) must be less than "+
			"ttlSeconds (%d), otherwise the warning is due before the session has gone idle",
			where, r.Lead, r.Poll, r.TTL)
	case r.Poll <= 0:
		return fmt.Errorf("%s: pollSeconds must be positive, got %d", where, r.Poll)
	case r.Poll >= r.Lead:
		// WarnAt subtracts Poll, so a coarse poll can no longer push a
		// warning past the lapse. It can still make the delivery window
		// wider than the promised lead itself, which means firing at
		// twice the warning the user asked for and a stream of
		// notifications far earlier than they wanted.
		return fmt.Errorf("%s: pollSeconds (%d) must be less than leadSeconds (%d), "+
			"otherwise the delivery window is wider than the lead it is meant to guarantee",
			where, r.Poll, r.Lead)
	}
	return nil
}

// candidatePaths returns config files nearest-last, so later files win.
func candidatePaths(dir string) []string {
	var paths []string
	if home, err := os.UserHomeDir(); err == nil {
		paths = append(paths, filepath.Join(home, ".config", "nowcast", "config.json"))
	}

	// Walk from the filesystem root down to dir so the nearest
	// .nowcast.json is appended last and therefore overrides.
	if dir != "" {
		if abs, err := filepath.Abs(dir); err == nil {
			var chain []string
			for p := abs; ; {
				chain = append(chain, filepath.Join(p, FileName))
				parent := filepath.Dir(p)
				if parent == p {
					break
				}
				p = parent
			}
			for i := len(chain) - 1; i >= 0; i-- {
				paths = append(paths, chain[i])
			}
		}
	}
	return paths
}

func readFile(path string) (Config, bool, error) {
	var c Config
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return c, false, nil
	}
	if err != nil {
		return c, false, err
	}
	if err := json.Unmarshal(data, &c); err != nil {
		return c, false, fmt.Errorf("%s: %w", path, err)
	}
	return c, true, nil
}
