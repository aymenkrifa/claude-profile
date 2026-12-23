package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"claude-profile/internal/paths"
	"claude-profile/internal/profile"
)

// refreshTimeout bounds one account's refresh; a normal one takes a second or two.
const refreshTimeout = 30 * time.Second

// cacheHold is how old a cache can be with Claude Code still declining to
// rewrite it. Observed at about a minute; the rest is margin.
const cacheHold = 2 * time.Minute

func cmdUsage(l paths.Layout, args []string) error {
	fs := flag.NewFlagSet("usage", flag.ExitOnError)
	refresh := fs.Bool("refresh", false, "ask Claude Code for current numbers instead of reading its cache")
	asJSON := fs.Bool("json", false, "print a JSON array, for scripts and agents")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: claude-profile usage [name...] [--refresh] [--json]")
		fs.PrintDefaults()
	}
	if err := parseFlags(fs, args); err != nil {
		return err
	}

	var profiles []profile.Profile
	if fs.NArg() == 0 {
		var err error
		if profiles, err = profile.Discover(l); err != nil {
			return err
		}
		if len(profiles) == 0 && !*asJSON {
			fmt.Println("no accounts yet -- claude-profile add <name>")
			return nil
		}
	}
	for _, name := range fs.Args() {
		p, err := profile.Load(l, name)
		if err != nil {
			return err
		}
		profiles = append(profiles, *p)
	}

	errs := make([]error, len(profiles))
	if *refresh {
		bin, err := exec.LookPath("claude")
		if err != nil {
			return fmt.Errorf("claude not found on PATH")
		}
		errs = refreshAll(bin, profiles)
	}
	recordAll(profiles)

	now := time.Now()
	missing, failed := false, 0
	var others []string // limits only some accounts have, so not a column
	for _, err := range errs {
		if err != nil {
			failed++
		}
	}
	if *asJSON {
		if err := writeUsageJSON(os.Stdout, profiles, errs, now); err != nil {
			return err
		}
		return refreshResult(failed, len(profiles))
	}

	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "PROFILE\tSESSION (5H)\tWEEK\tAS OF")
	for i := range profiles {
		p := &profiles[i]
		session, week, asOf := "-", "-", "never"
		if u := p.Usage(); u != nil {
			session, week = windowText(u.Session, now), windowText(u.Week, now)
			asOf = ageText(now.Sub(u.FetchedAt))
			for _, l := range u.Others {
				others = append(others, fmt.Sprintf("%s: %s %s", p.Name, l.Name, windowText(&l.Window, now)))
			}
		} else {
			missing = true
		}
		if errs[i] != nil {
			asOf += " (refresh failed)"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", p.Name, session, week, asOf)
	}
	if err := w.Flush(); err != nil {
		return err
	}
	if len(others) > 0 {
		fmt.Printf("\nother limits\n  %s\n", strings.Join(others, "\n  "))
	}
	for i, err := range errs {
		if err != nil {
			fmt.Fprintf(os.Stderr, "%s: %v\n", profiles[i].Name, err)
		}
	}
	if missing && failed == 0 {
		fmt.Fprintln(os.Stderr, "'never': nothing cached for that account -- try --refresh")
	}
	return refreshResult(failed, len(profiles))
}

func refreshResult(failed, total int) error {
	if failed == 0 {
		return nil
	}
	return fmt.Errorf("could not refresh %d of %d accounts", failed, total)
}

// usageJSON is one account in 'usage --json'. Scripts depend on these names.
// Whatever is not known is null, never zero: a zero would make a signed-out
// account look like the one with the most room left.
type usageJSON struct {
	Profile    string      `json:"profile"`
	Class      string      `json:"class"`
	Status     string      `json:"status"` // ok | no_data | refresh_failed
	Error      string      `json:"error,omitempty"`
	FetchedAt  *time.Time  `json:"fetched_at"`
	AgeSeconds *int64      `json:"age_seconds"`
	Session    *windowJSON `json:"session"`
	Week       *windowJSON `json:"week"`
	// Left out unless the account has them.
	Others []limitJSON     `json:"other_limits,omitempty"`
	Extra  *extraJSON      `json:"extra_usage,omitempty"`
	Shares []profile.Share `json:"week_by_product,omitempty"`
}

type limitJSON struct {
	Name   string `json:"name"`
	Group  string `json:"group,omitempty"`
	Scoped bool   `json:"scoped"` // for one model or surface; the others still work
	windowJSON
}

type extraJSON struct {
	Used         float64  `json:"used"`
	Cap          *float64 `json:"monthly_limit"` // null when there is none
	Currency     string   `json:"currency"`
	LimitReached bool     `json:"limit_reached"`
}

type windowJSON struct {
	UsedPercent *float64   `json:"used_percent"` // null once the window has reset
	ResetsAt    *time.Time `json:"resets_at"`
	ResetsIn    *int64     `json:"resets_in_seconds"` // null once it has reset
	// Left out when Claude Code recorded none, or the window has reset.
	Precise  *float64   `json:"used_percent_precise,omitempty"`
	Severity string     `json:"severity,omitempty"`
	StartsAt *time.Time `json:"started_at,omitempty"`
}

func writeUsageJSON(w io.Writer, profiles []profile.Profile, errs []error, now time.Time) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(usageRows(profiles, errs, now))
}

func usageRows(profiles []profile.Profile, errs []error, now time.Time) []usageJSON {
	out := make([]usageJSON, 0, len(profiles)) // [] rather than null when empty
	for i := range profiles {
		p := &profiles[i]
		row := usageJSON{Profile: p.Name, Class: p.Class, Status: "ok"}
		if u := p.Usage(); u != nil {
			at, age := u.FetchedAt.UTC().Truncate(time.Second), max(0, int64(now.Sub(u.FetchedAt).Seconds()))
			row.FetchedAt, row.AgeSeconds = &at, &age
			row.Session, row.Week = toWindowJSON(u.Session, now), toWindowJSON(u.Week, now)
			for _, l := range u.Others {
				row.Others = append(row.Others, limitJSON{l.Name, l.Group, l.Scoped, *toWindowJSON(&l.Window, now)})
			}
			if x := u.Extra; x != nil {
				row.Extra = &extraJSON{x.Used, x.Cap, x.Currency, x.LimitReached}
			}
			if row.Week != nil && row.Week.UsedPercent != nil {
				row.Shares = u.Shares
			}
		} else {
			row.Status = "no_data"
		}
		if errs[i] != nil {
			row.Status, row.Error = "refresh_failed", errs[i].Error()
		}
		out = append(out, row)
	}
	return out
}

func toWindowJSON(w *profile.Window, now time.Time) *windowJSON {
	if w == nil {
		return nil
	}
	pct := w.Percent
	if w.ResetsAt.IsZero() {
		return &windowJSON{UsedPercent: &pct, Precise: w.Precise, Severity: w.Severity}
	}
	at := w.ResetsAt.UTC().Truncate(time.Second)
	if !now.Before(w.ResetsAt) {
		return &windowJSON{ResetsAt: &at}
	}
	in := int64(w.ResetsAt.Sub(now).Seconds())
	out := &windowJSON{UsedPercent: &pct, ResetsAt: &at, ResetsIn: &in, Precise: w.Precise, Severity: w.Severity}
	if !w.StartsAt.IsZero() {
		start := w.StartsAt.UTC().Truncate(time.Second)
		out.StartsAt = &start
	}
	return out
}

// recordAll adds what is cached now to each account's history. A history that
// cannot be written is no reason to withhold the numbers themselves.
func recordAll(profiles []profile.Profile) {
	for i := range profiles {
		_ = profiles[i].RecordUsage()
	}
}

// refreshAll refreshes every profile at once; errs[i] belongs to profiles[i].
func refreshAll(bin string, profiles []profile.Profile) []error {
	errs := make([]error, len(profiles))
	var wg sync.WaitGroup
	for i := range profiles {
		wg.Go(func() { errs[i] = refreshUsage(bin, &profiles[i]) })
	}
	wg.Wait()
	return errs
}

// refreshUsage has Claude Code fetch one account's limits, which it then
// caches where Profile.Usage reads them. '/usage' is answered locally, with no
// model call; the other flags skip the MCP servers and settings that make up
// most of a normal start.
func refreshUsage(bin string, p *profile.Profile) error {
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), refreshTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "--strict-mcp-config", "--setting-sources", "",
		"--no-session-persistence", "-p", "/usage")
	cmd.Dir = p.Dir
	cmd.Env = append(withoutCredentials(os.Environ()), "CLAUDE_CONFIG_DIR="+p.Dir)
	// A child that outlives the kill must not hold the output pipe open.
	cmd.WaitDelay = time.Second
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		return fmt.Errorf("claude did not answer within %s", refreshTimeout)
	}
	if err != nil {
		if s := strings.TrimSpace(string(out)); s != "" {
			return fmt.Errorf("%w: %s", err, s)
		}
		return err
	}
	// Signed out, '/usage' still exits 0, so the cache is what tells -- except
	// that a recent one is left alone, and then the output has to vouch for it.
	u := p.Usage()
	fetched := u != nil && !u.FetchedAt.Before(start.Truncate(time.Millisecond))
	held := u != nil && start.Sub(u.FetchedAt) < cacheHold && strings.Contains(string(out), "% used")
	if !fetched && !held {
		return errors.New("claude returned no new usage; it may be signed out (claude-profile login " + p.Name + ")")
	}
	return nil
}

// withoutCredentials drops the variables that outrank a profile's own sign-in:
// with one set, every account would report the same numbers.
func withoutCredentials(env []string) []string {
	var out []string
	for _, kv := range env {
		switch key, _, _ := strings.Cut(kv, "="); key {
		case "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN":
		default:
			out = append(out, kv)
		}
	}
	return out
}

// windowText never shows a percentage whose window has since started over: what
// has been used of the new one is not known.
func windowText(w *profile.Window, now time.Time) string {
	if w == nil {
		return "-"
	}
	if w.ResetsAt.IsZero() {
		return fmt.Sprintf("%.0f%%", w.Percent)
	}
	at := w.ResetsAt.Local().Format("Mon 15:04")
	if !now.Before(w.ResetsAt) {
		return "? (reset " + at + ")"
	}
	return fmt.Sprintf("%.0f%% (resets %s)", w.Percent, at)
}

func ageText(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	}
	return fmt.Sprintf("%dd ago", int(d.Hours()/24))
}
