package main

import (
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"claude-profile/internal/fsx"
	"claude-profile/internal/paths"
)

// macApps maps browser commands as written on Linux to macOS app names.
var macApps = map[string]string{
	"firefox":        "Firefox",
	"google-chrome":  "Google Chrome",
	"chrome":         "Google Chrome",
	"chromium":       "Chromium",
	"brave":          "Brave Browser",
	"brave-browser":  "Brave Browser",
	"microsoft-edge": "Microsoft Edge",
	"edge":           "Microsoft Edge",
	"safari":         "Safari",
	"vivaldi":        "Vivaldi",
	"opera":          "Opera",
}

// browserArgv is the command line that opens url. An empty command means the
// system's default browser; otherwise it is one such as "firefox" or
// "google-chrome --new-window". On macOS a name that is no command on PATH
// is taken as an app's.
func browserArgv(command, url string, darwin bool, lookPath func(string) (string, error)) []string {
	argv := strings.Fields(command)
	if len(argv) == 0 {
		if darwin {
			return []string{"open", url}
		}
		return []string{"xdg-open", url}
	}
	if !darwin {
		return append(argv, url)
	}
	if _, err := lookPath(argv[0]); err == nil {
		return append(argv, url)
	}
	app, ok := macApps[strings.ToLower(argv[0])]
	if !ok {
		app = argv[0] // "Arc", say: open -a matches app names
	}
	out := []string{"open", "-a", app, url}
	if len(argv) > 1 {
		out = append(append(out, "--args"), argv[1:]...)
	}
	return out
}

func openBrowser(l paths.Layout, command, url string) error {
	return startDetached(browserArgv(command, url, l.Darwin(), exec.LookPath))
}

// startDetached runs a program in its own session, so that Ctrl-C here does not
// reach it, and does not wait for it.
func startDetached(argv []string) error {
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	return nil
}

// chromiumNames are the browsers that understand --app, in order of preference.
var chromiumNames = []string{"chromium", "chromium-browser", "google-chrome", "google-chrome-stable", "brave-browser", "microsoft-edge"}

// monitorBin finds a Chromium-family browser: the one asked for, or the first
// installed. Empty means there is none, or the one asked for is not one.
func monitorBin(l paths.Layout, command string) string {
	if command != "" {
		name := strings.Fields(command)[0]
		for _, c := range append([]string{"chrome", "brave", "edge"}, chromiumNames...) {
			if filepath.Base(name) != c {
				continue
			}
			if bin, err := exec.LookPath(name); err == nil {
				return bin
			}
			return macBin(l, macApps[filepath.Base(name)])
		}
		return ""
	}
	for _, name := range chromiumNames {
		if bin, err := exec.LookPath(name); err == nil {
			return bin
		}
	}
	for _, app := range []string{"Chromium", "Google Chrome", "Brave Browser", "Microsoft Edge"} {
		if bin := macBin(l, app); bin != "" {
			return bin
		}
	}
	return ""
}

func macBin(l paths.Layout, app string) string {
	if !l.Darwin() || app == "" {
		return ""
	}
	for _, root := range []string{"/Applications", filepath.Join(l.Home, "Applications")} {
		if bin := filepath.Join(root, app+".app", "Contents", "MacOS", app); fsx.Exists(bin) {
			return bin
		}
	}
	return ""
}

// monitorArgv opens url as a bare full-screen window. It gets a browser profile
// of its own: a Chromium that is already running ignores --start-fullscreen,
// and a separate profile is always a separate Chromium.
func monitorArgv(l paths.Layout, bin, url string) []string {
	return []string{bin,
		"--user-data-dir=" + monitorData(l, bin),
		"--no-first-run",
		"--no-default-browser-check",
		"--password-store=basic", // nothing to store, so no keyring prompt
		"--start-fullscreen",
		"--app=" + url,
	}
}

// monitorData is the monitor window's browser profile. A snap cannot write to
// hidden directories in the home, only to its own.
func monitorData(l paths.Layout, bin string) string {
	snap := filepath.Join(l.Home, "snap", "chromium", "common")
	if strings.HasPrefix(filepath.Base(bin), "chromium") && !l.Darwin() && fsx.Exists(snap) {
		return filepath.Join(snap, "claude-profile-monitor")
	}
	return filepath.Join(l.StateDir(), "monitor-"+filepath.Base(bin))
}
