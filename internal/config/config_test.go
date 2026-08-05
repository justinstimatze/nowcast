package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// isolate points HOME at a temp dir so a real ~/.config/nowcast/config.json
// on the developer's machine cannot change the result of these tests.
func isolate(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	return home
}

func TestDefaults(t *testing.T) {
	isolate(t)
	r, err := Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if r.TTL != 300 || r.Lead != 120 || r.Poll != 15 {
		t.Fatalf("defaults drifted: ttl=%d lead=%d poll=%d", r.TTL, r.Lead, r.Poll)
	}
	if r.WarnAt() != 165 {
		t.Fatalf("WarnAt = %d, want 165 (ttl - lead - poll)", r.WarnAt())
	}
	if !r.Enabled {
		t.Fatal("want enabled by default")
	}
}

func TestNearestProjectFileWins(t *testing.T) {
	home := isolate(t)
	write(t, filepath.Join(home, ".config", "nowcast", "config.json"), `{"ttlSeconds":3600,"leadSeconds":120}`)

	root := t.TempDir()
	nested := filepath.Join(root, "a", "b")
	write(t, filepath.Join(root, FileName), `{"ttlSeconds":900}`)
	write(t, filepath.Join(nested, FileName), `{"ttlSeconds":1800}`)

	r, err := Load(nested)
	if err != nil {
		t.Fatal(err)
	}
	if r.TTL != 1800 {
		t.Fatalf("TTL = %d, want 1800 from the nearest file", r.TTL)
	}
	// leadSeconds appears only in the global file, so it must survive
	// being overridden key-by-key rather than file-by-file.
	if r.Lead != 120 {
		t.Fatalf("Lead = %d, want 120 inherited from the global file", r.Lead)
	}
}

func TestPollMustBeatLead(t *testing.T) {
	isolate(t)
	dir := t.TempDir()
	// The failure this guards: a 60s poll against a 60s lead can deliver
	// the "warning" at the exact moment the cache lapses, or after it.
	write(t, filepath.Join(dir, FileName), `{"pollSeconds":60,"leadSeconds":60}`)

	_, err := Load(dir)
	if err == nil {
		t.Fatal("want an error when pollSeconds >= leadSeconds")
	}
	if !strings.Contains(err.Error(), "wider than the lead") {
		t.Fatalf("error should explain the consequence, got: %v", err)
	}
}

func TestLeadMustBeatTTL(t *testing.T) {
	isolate(t)
	dir := t.TempDir()
	write(t, filepath.Join(dir, FileName), `{"ttlSeconds":300,"leadSeconds":300}`)
	if _, err := Load(dir); err == nil {
		t.Fatal("want an error when leadSeconds >= ttlSeconds")
	}
}

func TestMalformedJSONIsAnError(t *testing.T) {
	isolate(t)
	dir := t.TempDir()
	write(t, filepath.Join(dir, FileName), `{"ttlSeconds": 300,}`)
	if _, err := Load(dir); err == nil {
		t.Fatal("a typo in the one setting the user wrote must not fall back to defaults silently")
	}
}

func TestDisabled(t *testing.T) {
	isolate(t)
	dir := t.TempDir()
	write(t, filepath.Join(dir, FileName), `{"enabled":false}`)
	r, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if r.Enabled {
		t.Fatal("want disabled")
	}
}

func TestLeadSecondsIsAFloorNotACeiling(t *testing.T) {
	// A warning is delivered somewhere in [WarnAt, WarnAt+Poll]. The
	// promise leadSeconds makes is about the worst case: firing at
	// TTL-Lead would deliver as little as Lead-Poll, which is the number
	// the config never mentions and the one a user actually hits. This
	// is the bug that produced a 45-second warning from leadSeconds: 60.
	isolate(t)
	dir := t.TempDir()
	write(t, filepath.Join(dir, FileName), `{"ttlSeconds":300,"leadSeconds":60,"pollSeconds":15}`)
	r, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}

	worstDelivery := r.WarnAt() + r.Poll
	if got := r.TTL - worstDelivery; got != r.Lead {
		t.Errorf("worst-case lead = %ds, want exactly leadSeconds (%d)", got, r.Lead)
	}
	bestDelivery := r.WarnAt()
	if got := r.TTL - bestDelivery; got != r.Lead+r.Poll {
		t.Errorf("best-case lead = %ds, want lead+poll (%d)", got, r.Lead+r.Poll)
	}
}

func TestLeadPlusPollMustFitInsideTTL(t *testing.T) {
	isolate(t)
	dir := t.TempDir()
	// WarnAt would be zero or negative: the warning is due before the
	// session has gone idle at all.
	write(t, filepath.Join(dir, FileName), `{"ttlSeconds":300,"leadSeconds":290,"pollSeconds":15}`)
	if _, err := Load(dir); err == nil {
		t.Fatal("want an error when leadSeconds + pollSeconds >= ttlSeconds")
	}
}
