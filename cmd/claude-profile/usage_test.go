package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"claude-profile/internal/profile"
)

func TestWindowText(t *testing.T) {
	now := time.Now()
	if got := windowText(nil, now); got != "-" {
		t.Errorf("no window = %q", got)
	}
	if got := windowText(&profile.Window{Percent: 86, ResetsAt: now.Add(time.Hour)}, now); !strings.HasPrefix(got, "86% (resets ") {
		t.Errorf("open window = %q", got)
	}
	if got := windowText(&profile.Window{Percent: 86, ResetsAt: now.Add(-time.Hour)}, now); strings.Contains(got, "86") {
		t.Errorf("a window that has reset still shows its old percentage: %q", got)
	}
}

func TestAgeText(t *testing.T) {
	for d, want := range map[time.Duration]string{
		10 * time.Second: "just now",
		5 * time.Minute:  "5m ago",
		30 * time.Hour:   "30h ago",
		72 * time.Hour:   "3d ago",
	} {
		if got := ageText(d); got != want {
			t.Errorf("ageText(%s) = %q, want %q", d, got, want)
		}
	}
}

func TestWithoutCredentials(t *testing.T) {
	got := withoutCredentials([]string{"HOME=/h", "ANTHROPIC_API_KEY=x", "ANTHROPIC_AUTH_TOKEN=x", "CLAUDE_CODE_OAUTH_TOKEN=x", "PATH=/b"})
	if !slices.Equal(got, []string{"HOME=/h", "PATH=/b"}) {
		t.Errorf("withoutCredentials = %v", got)
	}
}

// A signed-out Claude Code exits 0 without fetching anything, and that must not
// pass for a refresh even when older numbers are cached.
func TestRefreshUsage(t *testing.T) {
	p := &profile.Profile{Name: "a", Dir: t.TempDir()}
	write := func(path, body string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
	}
	doc := func(at time.Time) string {
		return fmt.Sprintf(`{"cachedUsageUtilization":{"fetchedAtMs":%d,"utilization":{"five_hour":{"utilization":5}}}}`, at.UnixMilli())
	}
	write(filepath.Join(p.Dir, ".claude.json"), doc(time.Now().Add(-time.Hour)), 0o600)
	bin := filepath.Join(t.TempDir(), "claude")

	write(bin, "#!/bin/sh\nexit 0\n", 0o755)
	if err := refreshUsage(bin, p); err == nil {
		t.Error("a run that fetched nothing passed for a refresh")
	}
	// Claude Code leaves a cache younger than about a minute as it is.
	write(filepath.Join(p.Dir, ".claude.json"), doc(time.Now().Add(-30*time.Second)), 0o600)
	if err := refreshUsage(bin, p); err == nil {
		t.Error("signed out with a recent cache passed for a refresh")
	}
	write(bin, "#!/bin/sh\necho 'Current session: 5% used'\n", 0o755)
	if err := refreshUsage(bin, p); err != nil {
		t.Errorf("recent cache left in place: %v", err)
	}
	write(filepath.Join(p.Dir, "next"), doc(time.Now().Add(time.Minute)), 0o600)
	write(bin, "#!/bin/sh\ncp \"$CLAUDE_CONFIG_DIR/next\" \"$CLAUDE_CONFIG_DIR/.claude.json\"\n", 0o755)
	if err := refreshUsage(bin, p); err != nil {
		t.Errorf("refresh that fetched: %v", err)
	}
}

func TestUsageJSON(t *testing.T) {
	now := time.Date(2026, 12, 23, 15, 0, 0, 0, time.UTC)
	a := profile.Profile{Name: "a", Class: "work", Dir: t.TempDir()}
	b := profile.Profile{Name: "b", Class: "personal", Dir: t.TempDir()}
	c := profile.Profile{Name: "c", Class: "work", Dir: t.TempDir()}
	// a's session window has reset since the fetch; its week has not.
	doc := fmt.Sprintf(`{"cachedUsageUtilization":{"fetchedAtMs":%d,"utilization":{
		"five_hour":{"utilization":86,"resets_at":"2026-12-23T14:00:00Z"},
		"seven_day":{"utilization":0,"resets_at":"2026-12-23T16:00:00Z"}}}}`, now.Add(-2*time.Hour).UnixMilli())
	if err := os.WriteFile(filepath.Join(a.Dir, ".claude.json"), []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := writeUsageJSON(&buf, []profile.Profile{a, b, c}, []error{nil, nil, errors.New("signed out")}, now); err != nil {
		t.Fatal(err)
	}
	want := `[
  {
    "profile": "a",
    "class": "work",
    "status": "ok",
    "fetched_at": "2026-12-23T13:00:00Z",
    "age_seconds": 7200,
    "session": {
      "used_percent": null,
      "resets_at": "2026-12-23T14:00:00Z",
      "resets_in_seconds": null
    },
    "week": {
      "used_percent": 0,
      "resets_at": "2026-12-23T16:00:00Z",
      "resets_in_seconds": 3600
    }
  },
  {
    "profile": "b",
    "class": "personal",
    "status": "no_data",
    "fetched_at": null,
    "age_seconds": null,
    "session": null,
    "week": null
  },
  {
    "profile": "c",
    "class": "work",
    "status": "refresh_failed",
    "error": "signed out",
    "fetched_at": null,
    "age_seconds": null,
    "session": null,
    "week": null
  }
]
`
	if buf.String() != want {
		t.Errorf("got:\n%s\nwant:\n%s", buf.String(), want)
	}
	buf.Reset()
	if err := writeUsageJSON(&buf, nil, nil, now); err != nil || buf.String() != "[]\n" {
		t.Errorf("no accounts = %q, %v; want []", buf.String(), err)
	}
}
