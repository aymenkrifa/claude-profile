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
