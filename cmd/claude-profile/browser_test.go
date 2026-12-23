package main

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"claude-profile/internal/paths"
)

func TestBrowserArgv(t *testing.T) {
	const url = "http://127.0.0.1:4747"
	onPath := func(name string) (string, error) {
		if name == "mybrowser" {
			return "/bin/mybrowser", nil
		}
		return "", errors.New("not found")
	}
	for _, c := range []struct {
		command string
		darwin  bool
		want    string
	}{
		{"", false, "xdg-open " + url},
		{"chromium --new-window", false, "chromium --new-window " + url},
		{"", true, "open " + url},
		{"mybrowser", true, "mybrowser " + url},
		{"chromium", true, "open -a Chromium " + url},
		{"Arc", true, "open -a Arc " + url},
		{"firefox --private-window", true, "open -a Firefox " + url + " --args --private-window"},
	} {
		if got := strings.Join(browserArgv(c.command, url, c.darwin, onPath), " "); got != c.want {
			t.Errorf("browserArgv(%q, darwin=%v) = %s, want %s", c.command, c.darwin, got, c.want)
		}
	}
}

func TestMonitorArgv(t *testing.T) {
	l := paths.Layout{Home: t.TempDir(), OS: "linux"}
	argv := monitorArgv(l, "/usr/bin/google-chrome", "http://127.0.0.1:4747/monitor")
	for _, want := range []string{"--app=http://127.0.0.1:4747/monitor", "--start-fullscreen", "--user-data-dir=" + l.StateDir() + "/monitor-google-chrome"} {
		if !slices.Contains(argv, want) {
			t.Errorf("monitorArgv lacks %s: %v", want, argv)
		}
	}
	if bin := monitorBin(l, "firefox"); bin != "" {
		t.Errorf("firefox has no --app, but monitorBin = %q", bin)
	}
}
