package profile

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// Window is one usage limit: how much of it is spent and when it starts over.
type Window struct {
	Percent  float64
	ResetsAt time.Time // zero when Claude Code recorded none
}

// Usage is the last answer Claude Code got about an account's limits. A nil
// window is one the account does not have.
type Usage struct {
	FetchedAt time.Time
	Account   string  // its UUID, when Claude Code recorded one
	Session   *Window // the five-hour window
	Week      *Window // seven days, all models
}

// Usage reads the limits Claude Code cached in .claude.json, without starting
// it. Nil means nothing usable is cached. The format is Claude Code's own and
// undocumented, so anything unexpected in it also reads as nothing cached.
func (p *Profile) Usage() *Usage {
	type window struct {
		Utilization *float64 `json:"utilization"`
		ResetsAt    string   `json:"resets_at"`
	}
	var doc struct {
		OAuth struct {
			UUID string `json:"accountUuid"`
		} `json:"oauthAccount"`
		Cached *struct {
			FetchedAtMs float64 `json:"fetchedAtMs"`
			AccountUUID string  `json:"accountUuid"`
			Utilization struct {
				FiveHour *window `json:"five_hour"`
				SevenDay *window `json:"seven_day"`
			} `json:"utilization"`
		} `json:"cachedUsageUtilization"`
	}
	data, err := os.ReadFile(filepath.Join(p.Dir, ".claude.json"))
	if err != nil || json.Unmarshal(data, &doc) != nil {
		return nil
	}
	c := doc.Cached
	if c == nil || c.FetchedAtMs <= 0 {
		return nil
	}
	// Signing a profile in as someone else can leave the previous account's
	// numbers behind.
	if c.AccountUUID != "" && c.AccountUUID != doc.OAuth.UUID {
		return nil
	}
	conv := func(w *window) *Window {
		if w == nil || w.Utilization == nil {
			return nil
		}
		at, _ := time.Parse(time.RFC3339, w.ResetsAt)
		return &Window{Percent: *w.Utilization, ResetsAt: at}
	}
	u := &Usage{
		FetchedAt: time.UnixMilli(int64(c.FetchedAtMs)),
		Account:   c.AccountUUID,
		Session:   conv(c.Utilization.FiveHour),
		Week:      conv(c.Utilization.SevenDay),
	}
	if u.Session == nil && u.Week == nil {
		return nil
	}
	return u
}
