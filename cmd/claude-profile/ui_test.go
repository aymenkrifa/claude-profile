package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"claude-profile/internal/paths"
	"claude-profile/internal/profile"
)

func uiFixture(t *testing.T) *uiServer {
	t.Helper()
	l := paths.Layout{Home: t.TempDir()}
	for _, name := range []string{"a", "b"} {
		p := &profile.Profile{Name: name, Dir: l.ConfigDir(name), Class: "work"}
		if err := p.WriteMarker(); err != nil {
			t.Fatal(err)
		}
	}
	return newUI(l)
}

func uiDo(s *uiServer, method, target, host string, header bool) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, nil)
	r.Host = host
	if header {
		r.Header.Set(uiHeader, "1")
	}
	w := httptest.NewRecorder()
	s.handler().ServeHTTP(w, r)
	return w
}

// Websites open in the same browser must not be able to read the page or start
// work through it.
func TestUIRefusesOtherOrigins(t *testing.T) {
	s := uiFixture(t)
	s.claude = func() (string, error) { return "", errors.New("must not be reached") }
	for _, c := range []struct {
		method, target, host string
		header               bool
		want                 int
	}{
		{"GET", "/", "127.0.0.1:4747", false, http.StatusFound},
		{"GET", "/usage", "127.0.0.1:4747", false, http.StatusOK},
		{"GET", "/usage/history", "127.0.0.1:4747", false, http.StatusOK},
		{"GET", "/monitor", "127.0.0.1:4747", false, http.StatusOK},
		{"POST", "/api/stop", "127.0.0.1:4747", false, http.StatusForbidden},
		{"PUT", "/api/settings", "127.0.0.1:4747", false, http.StatusForbidden},
		{"PUT", "/api/settings", "127.0.0.1:4747", true, http.StatusBadRequest},
		{"GET", "/logo.svg", "127.0.0.1:4747", false, http.StatusOK},
		{"GET", "/api/usage", "localhost:4747", false, http.StatusOK},
		{"GET", "/api/usage", "evil.example:4747", false, http.StatusForbidden},
		{"GET", "/", "127.0.0.1.evil.example", false, http.StatusForbidden},
		{"POST", "/api/usage/refresh", "127.0.0.1:4747", false, http.StatusForbidden},
		{"GET", "/api/usage/history?days=7", "127.0.0.1:4747", false, http.StatusOK},
		{"GET", "/api/usage/history?days=7", "evil.example:4747", false, http.StatusForbidden},
		{"GET", "/api/usage/history?days=0", "127.0.0.1:4747", false, http.StatusBadRequest},
		{"GET", "/api/usage/refresh", "127.0.0.1:4747", true, http.StatusNotFound},
	} {
		if w := uiDo(s, c.method, c.target, c.host, c.header); w.Code != c.want {
			t.Errorf("%s %s as %s = %d, want %d", c.method, c.target, c.host, w.Code, c.want)
		}
	}
}

func TestUIRefresh(t *testing.T) {
	s := uiFixture(t)
	// Stands in for a Claude Code signed in to a and signed out of b.
	bin := filepath.Join(t.TempDir(), "claude")
	script := `#!/bin/sh
echo ran >> "$CLAUDE_CONFIG_DIR/runs"
case "$CLAUDE_CONFIG_DIR" in *-a)
  echo '{"cachedUsageUtilization":{"fetchedAtMs":99999999999999,"utilization":{"five_hour":{"utilization":7}}}}' > "$CLAUDE_CONFIG_DIR/.claude.json" ;;
esac
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	s.claude = func() (string, error) { return bin, nil }
	statuses := func(w *httptest.ResponseRecorder) string {
		t.Helper()
		var doc struct{ Accounts []usageJSON }
		if err := json.Unmarshal(w.Body.Bytes(), &doc); err != nil {
			t.Fatalf("%v in %s", err, w.Body)
		}
		var out []string
		for _, a := range doc.Accounts {
			out = append(out, a.Profile+"="+a.Status)
		}
		return strings.Join(out, " ")
	}
	const host = "127.0.0.1:4747"
	if got := statuses(uiDo(s, "POST", "/api/usage/refresh?profile=a", host, true)); got != "a=ok b=no_data" {
		t.Errorf("refreshing a alone: %s", got)
	}
	if _, err := os.Stat(filepath.Join(s.l.ConfigDir("b"), "runs")); err == nil {
		t.Error("refreshing a also ran claude for b")
	}
	if got := statuses(uiDo(s, "POST", "/api/usage/refresh", host, true)); got != "a=ok b=refresh_failed" {
		t.Errorf("refreshing all: %s", got)
	}
	if got := statuses(uiDo(s, "GET", "/api/usage", host, false)); got != "a=ok b=refresh_failed" {
		t.Errorf("the failure was forgotten by the next poll: %s", got)
	}
}

func TestUISettings(t *testing.T) {
	s := uiFixture(t)
	read := func() string {
		var doc struct{ Settings json.RawMessage }
		if err := json.Unmarshal(uiDo(s, "GET", "/api/usage", "127.0.0.1", false).Body.Bytes(), &doc); err != nil {
			t.Fatal(err)
		}
		return string(doc.Settings)
	}
	if got := read(); got != "null" {
		t.Errorf("settings before any = %s, want null", got)
	}
	r := httptest.NewRequest("PUT", "/api/settings", strings.NewReader(`{"theme":"dark"}`))
	r.Host = "127.0.0.1"
	r.Header.Set(uiHeader, "1")
	w := httptest.NewRecorder()
	s.handler().ServeHTTP(w, r)
	if got := read(); w.Code != http.StatusNoContent || got != `{"theme":"dark"}` {
		t.Errorf("PUT = %d, then settings = %s", w.Code, got)
	}
}

// The server must outlast an open page however long it stays, and not one that
// has gone.
func TestUIIdle(t *testing.T) {
	s := uiFixture(t)
	srv := httptest.NewServer(s.handler())
	defer srv.Close()
	later := func() time.Duration { return s.idleFor(time.Now().Add(time.Hour)) }
	if later() == 0 {
		t.Error("no page yet, but not idle")
	}
	res, err := http.Get(srv.URL + "/api/events")
	if err != nil {
		t.Fatal(err)
	}
	if later() != 0 {
		t.Error("idle with a page open")
	}
	res.Body.Close()
	for range 100 {
		if later() != 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Error("still not idle after the page closed")
}

func TestUIPingAndStop(t *testing.T) {
	s := uiFixture(t)
	s.background = true
	srv := httptest.NewServer(s.handler())
	go func() { <-s.done; srv.Close() }()
	info, err := pingUI(srv.URL)
	if err != nil || info.Build != buildID() || !info.Background {
		t.Fatalf("ping = %+v, %v", info, err)
	}
	if err := stopUI(srv.URL); err != nil {
		t.Error(err)
	}
	other := httptest.NewServer(http.NotFoundHandler())
	defer other.Close()
	if _, err := pingUI(other.URL); err == nil {
		t.Error("another program's server passed for a dashboard")
	}
}
