package profile

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"time"

	"claude-profile/internal/fsx"
)

// HistoryFile holds an account's past usage, one Reading per line. It lives in
// the profile's own directory so that a rename carries it along and a purge
// takes it away.
const HistoryFile = "usage-history.jsonl"

// historyKeep is how far back PruneHistory leaves readings.
const historyKeep = 90 * 24 * time.Hour

// Reading is one recorded Usage. Times are unix seconds; a reset of 0 and a nil
// percentage mean Claude Code reported none.
type Reading struct {
	At           int64    `json:"t"`
	Account      string   `json:"a,omitempty"`
	Session      *float64 `json:"s"`
	SessionReset int64    `json:"sr,omitempty"`
	Week         *float64 `json:"w"`
	WeekReset    int64    `json:"wr,omitempty"`
	// To a decimal; absent from readings made before this was recorded.
	SessionPrecise *float64 `json:"sp,omitempty"`
	WeekPrecise    *float64 `json:"wp,omitempty"`
}

func (u *Usage) reading() Reading {
	r := Reading{At: u.FetchedAt.Unix(), Account: u.Account}
	conv := func(w *Window) (*float64, *float64, int64) {
		if w == nil {
			return nil, nil, 0
		}
		pct := w.Percent
		if w.ResetsAt.IsZero() {
			return &pct, w.Precise, 0
		}
		return &pct, w.Precise, w.ResetsAt.Unix()
	}
	r.Session, r.SessionPrecise, r.SessionReset = conv(u.Session)
	r.Week, r.WeekPrecise, r.WeekReset = conv(u.Week)
	return r
}

// sameNumbers ignores a reset time that wobbles by a few seconds, as the
// server's does.
func (r Reading) sameNumbers(o Reading) bool {
	eq := func(a, b *float64) bool { return (a == nil) == (b == nil) && (a == nil || *a == *b) }
	near := func(a, b int64) bool { return a-b < 60 && b-a < 60 }
	return r.Account == o.Account && eq(r.Session, o.Session) && eq(r.Week, o.Week) &&
		eq(r.SessionPrecise, o.SessionPrecise) && eq(r.WeekPrecise, o.WeekPrecise) &&
		near(r.SessionReset, o.SessionReset) && near(r.WeekReset, o.WeekReset)
}

// RecordUsage appends the cached usage to the history if it says something new:
// different numbers, or the same ones an hour on.
func (p *Profile) RecordUsage() error {
	u := p.Usage()
	if u == nil {
		return nil
	}
	r := u.reading()
	f, err := os.OpenFile(filepath.Join(p.Dir, HistoryFile), os.O_RDWR|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if last, ok := lastReading(f); ok {
		if r.At <= last.At || (r.sameNumbers(last) && r.At-last.At < 3600) {
			return nil
		}
	}
	line, err := json.Marshal(r)
	if err != nil {
		return err
	}
	_, err = f.Write(append(line, '\n'))
	return err
}

// lastReading reads only the end of the file: this runs every few seconds.
func lastReading(f *os.File) (Reading, bool) {
	var r Reading
	fi, err := f.Stat()
	if err != nil {
		return r, false
	}
	buf := make([]byte, min(fi.Size(), 1024))
	if _, err := f.ReadAt(buf, fi.Size()-int64(len(buf))); err != nil && err != io.EOF {
		return r, false
	}
	buf = bytes.TrimSpace(buf)
	line := buf[bytes.LastIndexByte(buf, '\n')+1:]
	return r, json.Unmarshal(line, &r) == nil
}

// History returns the readings since a time, oldest first, of the account the
// profile is signed in to now. Lines that do not parse are skipped.
func (p *Profile) History(since time.Time) ([]Reading, error) {
	all, err := p.readings()
	if err != nil {
		return nil, err
	}
	account := p.Account().UUID
	out := []Reading{}
	for _, r := range all {
		if r.At < since.Unix() || r.Account != account {
			continue
		}
		// Two processes can record the same fetch.
		if n := len(out); n > 0 && r.At <= out[n-1].At {
			continue
		}
		out = append(out, r)
	}
	return out, nil
}

// Pace is how fast each limit is being used lately, in percent per hour. Nil
// means the history does not reach back far enough to say.
type Pace struct {
	Session *float64 `json:"session"` // over about the last hour
	Week    *float64 `json:"week"`    // over about the last day, nights included
}

// Pace compares the cached usage with the history. An average over the whole
// window would count days the account sat idle as if they were its habit.
func (p *Profile) Pace() (Pace, error) {
	const hour, day = 3600, 24 * 3600
	var out Pace
	u := p.Usage()
	if u == nil {
		return out, nil
	}
	past, err := p.History(u.FetchedAt.Add(-2 * day * time.Second))
	if err != nil {
		return out, err
	}
	cur := u.reading()
	since := func(back int64, pick func(Reading) (whole, precise *float64, reset int64)) *float64 {
		now, nowPrecise, reset := pick(cur)
		if now == nil {
			return nil
		}
		for i := len(past) - 1; i >= 0; i-- {
			age := cur.At - past[i].At
			if age < back {
				continue
			}
			then, thenPrecise, r := pick(past[i])
			if age > 2*back || then == nil || r-reset >= 60 || reset-r >= 60 {
				return nil
			}
			// The whole numbers are rounded up, so one of each would not compare.
			if nowPrecise != nil && thenPrecise != nil {
				now, then = nowPrecise, thenPrecise
			}
			rate := max(0, *now-*then) / (float64(age) / hour)
			return &rate
		}
		return nil
	}
	out.Session = since(hour, func(r Reading) (*float64, *float64, int64) { return r.Session, r.SessionPrecise, r.SessionReset })
	out.Week = since(day, func(r Reading) (*float64, *float64, int64) { return r.Week, r.WeekPrecise, r.WeekReset })
	return out, nil
}

// PruneHistory drops readings past their keep.
func (p *Profile) PruneHistory(now time.Time) error {
	all, err := p.readings()
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	kept := 0
	for _, r := range all {
		if r.At >= now.Add(-historyKeep).Unix() {
			kept++
			if err := enc.Encode(r); err != nil {
				return err
			}
		}
	}
	if kept == len(all) {
		return nil
	}
	return fsx.WriteAtomic(filepath.Join(p.Dir, HistoryFile), buf.Bytes())
}

func (p *Profile) readings() ([]Reading, error) {
	f, err := os.Open(filepath.Join(p.Dir, HistoryFile))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []Reading
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var r Reading
		if json.Unmarshal(sc.Bytes(), &r) == nil && r.At > 0 {
			out = append(out, r)
		}
	}
	return out, sc.Err()
}
