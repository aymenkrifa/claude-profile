package profile

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Window is one usage limit: how much of it is spent and when it starts over.
type Window struct {
	Percent  float64   // as Claude shows it: a whole number, rounded up
	Precise  *float64  // the same to a decimal, when Claude Code recorded it
	Severity string    // normal, warning or critical by the server's reading; may be empty
	StartsAt time.Time // zero when Claude Code recorded none
	ResetsAt time.Time // zero when Claude Code recorded none
}

// Limit is one beyond the session and the week, as some plans have.
type Limit struct {
	Window
	Name   string
	Group  string // the server's: session, weekly, ...
	Scoped bool   // covers one model or surface, so the rest still works at 100%
}

// Extra is the paid usage that takes over when a limit is used up.
type Extra struct {
	Used         float64
	Cap          *float64 // nil when there is none
	Currency     string
	LimitReached bool
}

// Share is one product's part of the week, in percent of the week's limit.
type Share struct {
	Name    string  `json:"name"`
	Percent float64 `json:"percent"`
}

// Usage is the last answer Claude Code got about an account's limits. A nil
// window is one the account does not have.
type Usage struct {
	FetchedAt time.Time
	Account   string  // its UUID, when Claude Code recorded one
	Session   *Window // the five-hour window
	Week      *Window // seven days, all models
	Others    []Limit
	Extra     *Extra // nil when it is turned off
	Shares    []Share
}

// Usage reads the limits Claude Code cached in .claude.json, without starting
// it. Nil means nothing usable is cached. The format is Claude Code's own and
// undocumented, so anything unexpected in it also reads as nothing cached.
func (p *Profile) Usage() *Usage {
	var doc struct {
		OAuth struct {
			UUID string `json:"accountUuid"`
		} `json:"oauthAccount"`
		Cached *struct {
			FetchedAtMs float64                    `json:"fetchedAtMs"`
			AccountUUID string                     `json:"accountUuid"`
			Utilization map[string]json.RawMessage `json:"utilization"`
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
	u := &Usage{
		FetchedAt: time.UnixMilli(int64(c.FetchedAtMs)),
		Account:   c.AccountUUID,
		Session:   readWindow(c.Utilization["five_hour"]),
		Week:      readWindow(c.Utilization["seven_day"]),
		Extra:     readExtra(c.Utilization["extra_usage"]),
	}
	u.readLimits(c.Utilization["limits"])
	if u.Session == nil && u.Week == nil && len(u.Others) == 0 {
		return nil
	}
	u.readBreakdown(c.Utilization["seven_day_breakdown"])
	u.gradeBy(c.Utilization["meter"])
	return u
}

// Each part below is decoded by itself, so that one changing its format does
// not take the others with it.

func readWindow(raw json.RawMessage) *Window {
	var w struct {
		Utilization *float64        `json:"utilization"`
		Precise     json.RawMessage `json:"utilization_precise"`
		ResetsAt    string          `json:"resets_at"`
	}
	if json.Unmarshal(raw, &w) != nil || w.Utilization == nil {
		return nil
	}
	at, _ := time.Parse(time.RFC3339, w.ResetsAt)
	return &Window{Percent: *w.Utilization, Precise: optional[*float64](w.Precise), ResetsAt: at}
}

// optional decodes a field that can be done without: nothing if it is not of
// the type it used to be.
func optional[T any](raw json.RawMessage) T {
	var v, none T
	if json.Unmarshal(raw, &v) != nil {
		return none
	}
	return v
}

// readLimits reads the list that holds every limit of the account. For the
// session and the week it adds only what their own fields lack.
func (u *Usage) readLimits(raw json.RawMessage) {
	var list []json.RawMessage
	if json.Unmarshal(raw, &list) != nil {
		return
	}
	for _, item := range list {
		var l struct {
			Kind     string          `json:"kind"`
			Group    json.RawMessage `json:"group"`
			Percent  *float64        `json:"percent"`
			Precise  json.RawMessage `json:"percent_precise"`
			Severity json.RawMessage `json:"severity"`
			ResetsAt string          `json:"resets_at"`
			Scope    json.RawMessage `json:"scope"`
		}
		if json.Unmarshal(item, &l) != nil || l.Percent == nil || l.Kind == "" {
			continue
		}
		at, _ := time.Parse(time.RFC3339, l.ResetsAt)
		w := Window{Percent: *l.Percent, Precise: optional[*float64](l.Precise), Severity: optional[string](l.Severity), ResetsAt: at}
		own := map[string]**Window{"session": &u.Session, "weekly_all": &u.Week}[l.Kind]
		switch {
		case own == nil:
			scope := optional[map[string]json.RawMessage](l.Scope)
			name := scopeName(scope)
			if name == "" {
				name = strings.ReplaceAll(l.Kind, "_", " ")
				name = strings.ToUpper(name[:1]) + name[1:]
			}
			scoped := len(scope) > 0 || strings.HasSuffix(l.Kind, "_scoped")
			u.Others = append(u.Others, Limit{Window: w, Name: name, Group: optional[string](l.Group), Scoped: scoped})
		case *own == nil:
			*own = &w
		default:
			(*own).Severity = w.Severity
		}
	}
}

// scopeName is the server's label for the model or surface a limit covers.
func scopeName(scope map[string]json.RawMessage) string {
	for _, key := range []string{"model", "surface"} {
		var named struct {
			Name string `json:"display_name"`
		}
		if json.Unmarshal(scope[key], &named) == nil && named.Name != "" {
			return named.Name
		}
		var plain string
		if json.Unmarshal(scope[key], &plain) == nil && plain != "" {
			return plain
		}
	}
	return ""
}

func readExtra(raw json.RawMessage) *Extra {
	var e struct {
		Enabled      bool     `json:"is_enabled"`
		LimitReached bool     `json:"spend_limit_reached"`
		Used         *float64 `json:"used_credits"`
		Cap          *float64 `json:"monthly_limit"`
		Currency     string   `json:"currency"`
		Decimals     *int     `json:"decimal_places"`
	}
	if json.Unmarshal(raw, &e) != nil || !e.Enabled {
		return nil
	}
	unit := 100.0 // amounts are in cents, or whatever the currency has
	if e.Decimals != nil {
		unit = math.Pow10(*e.Decimals)
	}
	x := &Extra{Currency: e.Currency, LimitReached: e.LimitReached}
	if e.Used != nil {
		x.Used = *e.Used / unit
	}
	if e.Cap != nil {
		c := *e.Cap / unit
		x.Cap = &c
	}
	return x
}

func (u *Usage) readBreakdown(raw json.RawMessage) {
	var b struct {
		StartedAt string `json:"window_started_at"`
		Rows      []struct {
			Name    string  `json:"display_name"`
			Percent float64 `json:"percent_of_limit"`
		} `json:"rows"`
	}
	if json.Unmarshal(raw, &b) != nil {
		return
	}
	for _, r := range b.Rows {
		if r.Percent > 0 && r.Name != "" {
			u.Shares = append(u.Shares, Share{r.Name, r.Percent})
		}
	}
	if u.Week == nil {
		return
	}
	// A start more than a week before the reset is an earlier window's.
	at, err := time.Parse(time.RFC3339, b.StartedAt)
	if length := u.Week.ResetsAt.Sub(at); err == nil && length > 0 && length <= 7*24*time.Hour+time.Minute {
		u.Week.StartsAt = at
	}
}

// gradeBy fills in the severity the server left out, by its own thresholds.
func (u *Usage) gradeBy(raw json.RawMessage) {
	var m struct {
		Warning  float64 `json:"warning"`
		Critical float64 `json:"critical"`
	}
	if json.Unmarshal(raw, &m) != nil || m.Warning <= 0 || m.Critical <= 0 {
		return
	}
	grade := func(w *Window) {
		switch {
		case w == nil || w.Severity != "":
		case w.Percent >= m.Critical:
			w.Severity = "critical"
		case w.Percent >= m.Warning:
			w.Severity = "warning"
		default:
			w.Severity = "normal"
		}
	}
	grade(u.Session)
	grade(u.Week)
	for i := range u.Others {
		grade(&u.Others[i].Window)
	}
}
