package profile

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestHistory(t *testing.T) {
	p := &Profile{Dir: t.TempDir()}
	record := func(at int64, account string, session float64, reset string) {
		t.Helper()
		doc := fmt.Sprintf(`{"oauthAccount":{"emailAddress":"x@y.z","accountUuid":%q},"cachedUsageUtilization":{"fetchedAtMs":%d,"accountUuid":%q,
			"utilization":{"five_hour":{"utilization":%v,"resets_at":%q}}}}`, account, at*1000, account, session, reset)
		if err := os.WriteFile(filepath.Join(p.Dir, ".claude.json"), []byte(doc), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := p.RecordUsage(); err != nil {
			t.Fatal(err)
		}
	}
	times := func(since int64) string {
		t.Helper()
		h, err := p.History(time.Unix(since, 0))
		if err != nil {
			t.Fatal(err)
		}
		var out []int64
		for _, r := range h {
			out = append(out, r.At)
		}
		return fmt.Sprint(out)
	}
	const base = 1_800_000_000
	const reset, wobble = "2027-01-15T12:00:00Z", "2027-01-15T12:00:01Z"
	record(base, "a", 5, reset)
	record(base, "a", 5, reset)      // the same fetch again
	record(base+60, "a", 5, wobble)  // nothing new
	record(base+120, "a", 6, reset)  // more used
	record(base+4000, "a", 6, reset) // the same, but an hour on
	if got, want := times(0), fmt.Sprint([]int64{base, base + 120, base + 4000}); got != want {
		t.Errorf("history = %s, want %s", got, want)
	}
	if got, want := times(base+100), fmt.Sprint([]int64{base + 120, base + 4000}); got != want {
		t.Errorf("since = %s, want %s", got, want)
	}
	if fi, err := os.Stat(filepath.Join(p.Dir, HistoryFile)); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("history file: %v %v, want mode 0600", fi, err)
	}

	// Signed in as someone else, the profile must not show the first one's past.
	record(base+5000, "b", 1, reset)
	if got, want := times(0), fmt.Sprint([]int64{base + 5000}); got != want {
		t.Errorf("after switching accounts = %s, want %s", got, want)
	}

	if err := p.PruneHistory(time.Unix(base+4500, 0).Add(historyKeep)); err != nil {
		t.Fatal(err)
	}
	if all, _ := p.readings(); len(all) != 1 {
		t.Errorf("prune left %d readings, want 1", len(all))
	}
}

// An account idle for days and then used hard must be judged by the use.
func TestPace(t *testing.T) {
	const now, hour = int64(1_800_000_000), int64(3600)
	iso := func(at int64) string { return time.Unix(at, 0).UTC().Format(time.RFC3339) }
	sr, wr := now+2*hour, now+34*hour
	doc := fmt.Sprintf(`{"cachedUsageUtilization":{"fetchedAtMs":%d,"utilization":{
		"five_hour":{"utilization":90,"resets_at":%q},"seven_day":{"utilization":16,"resets_at":%q}}}}`, now*1000, iso(sr), iso(wr))
	line := func(at int64, s float64, sr int64, w float64) string {
		return fmt.Sprintf(`{"t":%d,"s":%v,"sr":%d,"w":%v,"wr":%d}`+"\n", at, s, sr, w, wr)
	}
	str := func(f *float64) string {
		if f == nil {
			return "nil"
		}
		return fmt.Sprintf("%.2f", *f)
	}
	for _, c := range []struct{ name, history, session, week string }{
		{"no history", "", "nil", "nil"},
		{"too recent", line(now-hour/2, 80, sr, 15), "nil", "nil"},
		{"a day of it", line(now-25*hour, 5, sr-25*hour, 0) + line(now-hour, 60, sr, 12), "30.00", "0.64"},
		{"an earlier session", line(now-hour, 60, sr-5*hour, 12), "nil", "nil"},
		{"too long ago", line(now-3*hour, 10, sr, 2), "nil", "nil"},
	} {
		p := &Profile{Dir: t.TempDir()}
		for name, body := range map[string]string{".claude.json": doc, HistoryFile: c.history} {
			if err := os.WriteFile(filepath.Join(p.Dir, name), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		got, err := p.Pace()
		if err != nil || str(got.Session) != c.session || str(got.Week) != c.week {
			t.Errorf("%s: pace = %s, %s (%v), want %s, %s", c.name, str(got.Session), str(got.Week), err, c.session, c.week)
		}
	}
}

// The whole numbers are rounded up, so a precise one must never be compared
// with a whole one from before precise ones were recorded.
func TestPacePrecise(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	reset := now.Add(2 * time.Hour)
	doc := fmt.Sprintf(`{"cachedUsageUtilization":{"fetchedAtMs":%d,"utilization":{
		"five_hour":{"utilization":47,"utilization_precise":46.2,"resets_at":%q}}}}`, now.UnixMilli(), reset.Format(time.RFC3339))
	for past, want := range map[string]float64{`"s":46`: 1, `"s":46,"sp":45.7`: 0.5} {
		p := &Profile{Dir: t.TempDir()}
		line := fmt.Sprintf(`{"t":%d,%s,"sr":%d,"w":null}`+"\n", now.Add(-time.Hour).Unix(), past, reset.Unix())
		for name, body := range map[string]string{".claude.json": doc, HistoryFile: line} {
			if err := os.WriteFile(filepath.Join(p.Dir, name), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		got, err := p.Pace()
		if err != nil || got.Session == nil || *got.Session < want-.01 || *got.Session > want+.01 {
			t.Errorf("%s: pace = %v (%v), want %v", past, got.Session, err, want)
		}
	}
}
