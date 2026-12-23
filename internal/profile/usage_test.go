package profile

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestUsage(t *testing.T) {
	const windows = `"utilization":{"five_hour":{"utilization":86,"resets_at":"2026-12-23T15:40:00+00:00"},"seven_day":{"utilization":16.5,"resets_at":null}}`
	cases := []struct {
		name, doc string
		want      bool
	}{
		{"cached", `{"oauthAccount":{"accountUuid":"a"},"cachedUsageUtilization":{"fetchedAtMs":1798034924648,"accountUuid":"a",` + windows + `}}`, true},
		{"another account's", `{"oauthAccount":{"accountUuid":"b"},"cachedUsageUtilization":{"fetchedAtMs":1798034924648,"accountUuid":"a",` + windows + `}}`, false},
		{"never fetched", `{"oauthAccount":{"accountUuid":"a"}}`, false},
		{"no windows", `{"oauthAccount":{"accountUuid":"a"},"cachedUsageUtilization":{"fetchedAtMs":1,"accountUuid":"a","utilization":{}}}`, false},
		{"changed format", `{"cachedUsageUtilization":"soon"}`, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := &Profile{Dir: t.TempDir()}
			if err := os.WriteFile(filepath.Join(p.Dir, ".claude.json"), []byte(c.doc), 0o600); err != nil {
				t.Fatal(err)
			}
			u := p.Usage()
			if (u != nil) != c.want {
				t.Fatalf("Usage() = %+v, want present=%v", u, c.want)
			}
			if u == nil {
				return
			}
			if u.FetchedAt.UnixMilli() != 1798034924648 || u.Session.Percent != 86 || u.Week.Percent != 16.5 {
				t.Errorf("Usage() = %+v %+v %+v", u, u.Session, u.Week)
			}
			if !u.Session.ResetsAt.Equal(time.Date(2026, 12, 23, 15, 40, 0, 0, time.UTC)) || !u.Week.ResetsAt.IsZero() {
				t.Errorf("resets = %v, %v", u.Session.ResetsAt, u.Week.ResetsAt)
			}
		})
	}
	if u := (&Profile{Dir: t.TempDir()}).Usage(); u != nil {
		t.Errorf("no .claude.json: Usage() = %+v, want nil", u)
	}
}

func usageOf(t *testing.T, utilization string) *Usage {
	t.Helper()
	p := &Profile{Dir: t.TempDir()}
	doc := `{"cachedUsageUtilization":{"fetchedAtMs":1798034924648,"utilization":` + utilization + `}}`
	if err := os.WriteFile(filepath.Join(p.Dir, ".claude.json"), []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	return p.Usage()
}

const plainWindows = `"five_hour":{"utilization":46,"utilization_precise":45.3,"resets_at":"2026-12-23T20:40:00Z"},
	"seven_day":{"utilization":90,"utilization_precise":89.1,"resets_at":"2026-12-28T14:00:00Z"}`

func TestUsageOtherLimits(t *testing.T) {
	u := usageOf(t, `{`+plainWindows+`,"limits":[
		{"kind":"session","group":"session","percent":46,"severity":"normal"},
		"not a limit",
		{"kind":"weekly_scoped","group":"weekly","percent":"lots"},
		{"kind":"weekly_scoped","group":"weekly","percent":100,"severity":"critical","resets_at":"2026-12-28T14:00:00Z","scope":{"model":{"id":null,"display_name":"Opus"}}},
		{"kind":"weekly_scoped","group":"weekly","percent":0,"is_active":false,"scope":{"surface":"Design"}},
		{"kind":"team_daily","group":"daily","percent":12,"scope":null}],
		"seven_day_breakdown":{"window_started_at":"2026-12-21T14:00:00Z","rows":[{"display_name":"Claude Code","percent_of_limit":60},{"display_name":"Other","percent_of_limit":0}]},
		"meter":{"warning":75,"critical":90}}`)
	if u == nil {
		t.Fatal("a malformed limit took the rest with it")
	}
	if u.Session.Severity != "normal" || u.Week.Severity != "critical" || *u.Session.Precise != 45.3 {
		t.Errorf("session %+v, week %+v", u.Session, u.Week)
	}
	if len(u.Others) != 3 {
		t.Fatalf("others = %+v", u.Others)
	}
	for i, want := range []Limit{{Name: "Opus", Scoped: true}, {Name: "Design", Scoped: true}, {Name: "Team daily"}} {
		if got := u.Others[i]; got.Name != want.Name || got.Scoped != want.Scoped {
			t.Errorf("others[%d] = %+v, want %+v", i, got, want)
		}
	}
	if got := u.Week.ResetsAt.Sub(u.Week.StartsAt); got != 7*24*time.Hour {
		t.Errorf("week is %s long", got)
	}
	if len(u.Shares) != 1 || u.Shares[0] != (Share{"Claude Code", 60}) {
		t.Errorf("shares = %+v", u.Shares)
	}
}

func TestUsageOptionalPartsChangeFormat(t *testing.T) {
	u := usageOf(t, `{`+plainWindows+`,"limits":"x","extra_usage":[1],"seven_day_breakdown":7,"meter":"y"}`)
	if u == nil || u.Session == nil || u.Week == nil || u.Session.Percent != 46 {
		t.Errorf("Usage() = %+v", u)
	}
	// The list alone will do.
	u = usageOf(t, `{"limits":[{"kind":"session","percent":5},{"kind":"weekly_all","percent":6}]}`)
	if u == nil || u.Session == nil || u.Week == nil || u.Week.Percent != 6 {
		t.Errorf("limits alone = %+v", u)
	}
}

func TestUsageExtra(t *testing.T) {
	if u := usageOf(t, `{`+plainWindows+`,"extra_usage":{"is_enabled":false,"used_credits":500}}`); u.Extra != nil {
		t.Errorf("turned off, yet Extra = %+v", u.Extra)
	}
	u := usageOf(t, `{`+plainWindows+`,"extra_usage":{"is_enabled":true,"used_credits":1230,"monthly_limit":5000,"currency":"USD","decimal_places":2}}`)
	if x := u.Extra; x == nil || x.Used != 12.3 || x.Cap == nil || *x.Cap != 50 || x.LimitReached {
		t.Errorf("Extra = %+v", x)
	}
	if u = usageOf(t, `{`+plainWindows+`,"extra_usage":{"is_enabled":true,"monthly_limit":null}}`); u.Extra == nil || u.Extra.Cap != nil {
		t.Errorf("no cap: Extra = %+v", u.Extra)
	}
}

func TestUsageOptionalFieldsChangeType(t *testing.T) {
	u := usageOf(t, `{"five_hour":{"utilization":46,"utilization_precise":"45.3","resets_at":"2026-12-23T20:40:00Z"},"limits":[
		{"kind":"session","percent":46,"severity":3},
		{"kind":"weekly_all","percent":90,"percent_precise":{},"severity":[]},
		{"kind":"weekly_scoped","group":7,"percent":12,"percent_precise":"x","scope":"Opus"}]}`)
	if u == nil || u.Session == nil || u.Week == nil || len(u.Others) != 1 {
		t.Fatalf("Usage() = %+v", u)
	}
	for name, w := range map[string]*Window{"session": u.Session, "week": u.Week, "other": &u.Others[0].Window} {
		if w.Percent == 0 || w.Precise != nil || w.Severity != "" {
			t.Errorf("%s = %+v", name, w)
		}
	}
	if !u.Others[0].Scoped {
		t.Error("a scoped limit stopped being one")
	}
}
