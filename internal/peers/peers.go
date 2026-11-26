// Package peers lets Claude Code sessions in different profiles find each
// other.
//
// Claude Code's own session messaging (ListAgents / SendMessage) is already
// machine-wide underneath: every session listens on a socket in one shared
// directory ($XDG_RUNTIME_DIR/cc-socks). What keeps profiles apart is only
// discovery. A session lists the peers it finds in its own
// $CLAUDE_CONFIG_DIR/sessions/, where each live session keeps a <pid>.json
// record and a <pid>.<hash>.key token.
//
// This package hardlinks those two files into the sessions/ directory of every
// profile that shares a peer group with the session's own profile, and takes
// the links away again when the session ends or the profiles stop sharing a
// group.
//
// Hardlinks rather than copies or symlinks, for three reasons:
//   - Claude reads the directory with lstat and skips anything that is not a
//     regular file, so a symlink is never listed.
//   - A copy goes stale: Claude rewrites the pid record in place as the
//     session goes busy or idle, and a hardlink sees every rewrite.
//   - A replaced file (a re-issued key) gets a new inode, which the sync spots
//     and re-links.
//
// None of this is a security boundary. Any process of the same user can reach
// any session's socket directly; groups decide only who is listed where.
package peers

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"syscall"

	"claude-profile/internal/fsx"
	"claude-profile/internal/profile"
)

// The two record shapes Claude Code keeps per live session. Anything else in
// sessions/ (.fleetview-heartbeat, temp files) belongs to that profile alone.
var (
	recordRE = regexp.MustCompile(`^(\d+)\.json$`)
	keyRE    = regexp.MustCompile(`^(\d+)\.[0-9a-f]{64}\.key$`)
)

// SessionsDir is where a profile's sessions register themselves.
func SessionsDir(p profile.Profile) string { return filepath.Join(p.Dir, "sessions") }

// sessionPid returns the pid a session file belongs to, or false if the name
// is not one of the two record shapes.
func sessionPid(name string) (int, bool) {
	m := recordRE.FindStringSubmatch(name)
	if m == nil {
		m = keyRE.FindStringSubmatch(name)
	}
	if m == nil {
		return 0, false
	}
	pid, err := strconv.Atoi(m[1])
	return pid, err == nil && pid > 0
}

// Env is what a sync needs to know about running processes. Tests replace it.
type Env struct {
	// Alive reports whether pid is a running process.
	Alive func(pid int) bool
	// Origin returns the CLAUDE_CONFIG_DIR a process was started with, or ""
	// when that cannot be read (another platform, or a session started
	// without one).
	Origin func(pid int) string
}

// System is the Env for this machine.
func System() Env { return Env{Alive: alive, Origin: origin} }

// Mirror is one link this tool made.
type Mirror struct {
	Path string `json:"path"` // the link, in another profile's sessions/
	Src  string `json:"src"`  // the session's own file
	Ino  uint64 `json:"ino"`  // inode both names pointed to when linked
}

// Manifest records every link this tool made. It is how a later run tells its
// own links from a session's own files when the process environment cannot
// say, and it is the only thing a cleanup ever deletes.
type Manifest struct {
	Mirrors []Mirror `json:"mirrors"`
}

// LoadManifest reads the manifest at path; a missing file is an empty one.
func LoadManifest(path string) (Manifest, error) {
	var m Manifest
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return m, err
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return m, fmt.Errorf("%s: %w", path, err)
	}
	return m, nil
}

// Save writes the manifest atomically.
func (m Manifest) Save(path string) error {
	sort.Slice(m.Mirrors, func(i, j int) bool { return m.Mirrors[i].Path < m.Mirrors[j].Path })
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return fsx.WriteAtomic(path, append(data, '\n'))
}

func (m Manifest) byPath() map[string]Mirror {
	out := make(map[string]Mirror, len(m.Mirrors))
	for _, x := range m.Mirrors {
		out[x.Path] = x
	}
	return out
}

func equal(a, b Manifest) bool {
	if len(a.Mirrors) != len(b.Mirrors) {
		return false
	}
	am := a.byPath()
	for _, x := range b.Mirrors {
		if am[x.Path] != x {
			return false
		}
	}
	return true
}

// Session is one live session's files in its own profile.
type Session struct {
	Profile string
	Pid     int
	Files   []string // full paths in the profile's own sessions/
	ino     map[string]uint64
}

// Name is the session's peer name as Claude shows it, read from its record.
func (s Session) Name() string {
	for _, f := range s.Files {
		if !recordRE.MatchString(filepath.Base(f)) {
			continue
		}
		var rec struct {
			Name string `json:"name"`
		}
		if data, err := os.ReadFile(f); err == nil && json.Unmarshal(data, &rec) == nil {
			return rec.Name
		}
	}
	return ""
}

func inode(fi fs.FileInfo) uint64 {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return uint64(st.Ino)
	}
	return 0
}

// Native returns the live sessions that each profile owns, as opposed to the
// links this tool put there. A process's CLAUDE_CONFIG_DIR is the authority
// when it can be read; otherwise a file counts as a link only if the manifest
// says this tool made it and it is still that same inode.
func Native(profiles []profile.Profile, man Manifest, env Env) []Session {
	ours := man.byPath()
	var out []Session
	for _, p := range profiles {
		dir := SessionsDir(p)
		ents, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		byPid := map[int]*Session{}
		for _, e := range ents {
			pid, ok := sessionPid(e.Name())
			if !ok || !e.Type().IsRegular() {
				continue
			}
			path := filepath.Join(dir, e.Name())
			fi, err := os.Lstat(path)
			if err != nil {
				continue
			}
			ino := inode(fi)
			if o := env.Origin(pid); o != "" {
				if filepath.Clean(o) != filepath.Clean(p.Dir) {
					continue
				}
			} else if m, ok := ours[path]; ok && m.Ino == ino {
				continue
			}
			if !env.Alive(pid) {
				continue // Claude sweeps its own dead records
			}
			s := byPid[pid]
			if s == nil {
				s = &Session{Profile: p.Name, Pid: pid, ino: map[string]uint64{}}
				byPid[pid] = s
			}
			s.Files = append(s.Files, path)
			s.ino[path] = ino
		}
		for _, s := range byPid {
			sort.Strings(s.Files)
			out = append(out, *s)
		}
	}
	// With neither the process environment nor the manifest to go on (a lost
	// manifest on macOS), a link looks exactly like the file it links to. A
	// file that more than one profile appears to own is skipped rather than
	// guessed at: guessing wrong would push one group's session into another.
	owners := map[uint64]map[string]bool{}
	for _, s := range out {
		for _, ino := range s.ino {
			if owners[ino] == nil {
				owners[ino] = map[string]bool{}
			}
			owners[ino][s.Profile] = true
		}
	}
	kept := out[:0]
	for _, s := range out {
		ambiguous := false
		for _, ino := range s.ino {
			if len(owners[ino]) > 1 {
				ambiguous = true
			}
		}
		if !ambiguous {
			kept = append(kept, s)
		}
	}
	out = kept
	sort.Slice(out, func(i, j int) bool {
		if out[i].Profile != out[j].Profile {
			return out[i].Profile < out[j].Profile
		}
		return out[i].Pid < out[j].Pid
	})
	return out
}

// Shared reports whether two profiles have a group in common.
func Shared(a, b profile.Profile) bool {
	for _, g := range a.Groups {
		if b.InGroup(g) {
			return true
		}
	}
	return false
}

// Neighbours are the other profiles that see p's sessions.
func Neighbours(p profile.Profile, profiles []profile.Profile) []profile.Profile {
	var out []profile.Profile
	for _, q := range profiles {
		if q.Name != p.Name && Shared(p, q) {
			out = append(out, q)
		}
	}
	return out
}

// Action is one change a sync makes.
type Action struct {
	Kind string // link | relink | unlink
	Src  string // the session's own file (empty for unlink)
	Dst  string // the link
}

func (a Action) String() string {
	if a.Kind == "unlink" {
		return fmt.Sprintf("unlink %s", a.Dst)
	}
	return fmt.Sprintf("%-6s %s -> %s", a.Kind, a.Dst, a.Src)
}

// Plan works out the links that should exist and the changes that get there
// from what is on disk now. It changes nothing.
func Plan(profiles []profile.Profile, man Manifest, env Env) []Action {
	acts, _ := plan(profiles, man, env)
	return acts
}

func plan(profiles []profile.Profile, man Manifest, env Env) ([]Action, map[string]Mirror) {
	ours := man.byPath()
	byName := map[string]profile.Profile{}
	for _, p := range profiles {
		byName[p.Name] = p
	}
	want := map[string]Mirror{}
	native := Native(profiles, man, env)
	own := map[string]bool{} // a live session's own files: never a target
	for _, s := range native {
		for _, f := range s.Files {
			own[f] = true
		}
	}
	for _, s := range native {
		for _, q := range Neighbours(byName[s.Profile], profiles) {
			for _, src := range s.Files {
				dst := filepath.Join(SessionsDir(q), filepath.Base(src))
				if _, dup := want[dst]; !dup && !own[dst] {
					want[dst] = Mirror{Path: dst, Src: src, Ino: s.ino[src]}
				}
			}
		}
	}

	var acts []Action
	dsts := make([]string, 0, len(want))
	for d := range want {
		dsts = append(dsts, d)
	}
	sort.Strings(dsts)
	for _, dst := range dsts {
		w := want[dst]
		fi, err := os.Lstat(dst)
		switch {
		case err != nil:
			acts = append(acts, Action{Kind: "link", Src: w.Src, Dst: dst})
		case inode(fi) == w.Ino:
			// already the same file
		case ours[dst].Path != "":
			acts = append(acts, Action{Kind: "relink", Src: w.Src, Dst: dst})
		default:
			// Something this tool did not make holds the name. Leave it.
		}
	}
	for _, m := range man.Mirrors {
		if _, keep := want[m.Path]; keep || own[m.Path] {
			continue
		}
		if fi, err := os.Lstat(m.Path); err == nil && inode(fi) == m.Ino {
			acts = append(acts, Action{Kind: "unlink", Dst: m.Path})
		}
	}
	return acts, want
}

// Result reports what a sync did.
type Result struct {
	Actions []Action
	Errors  []error
}

// Sync brings the links in line with the groups: Plan, then apply it, then
// record what now exists. With dryRun it only plans.
func Sync(profiles []profile.Profile, manifestPath string, env Env, dryRun bool) (Result, error) {
	unlock, err := lock(manifestPath)
	if err != nil {
		return Result{}, err
	}
	defer unlock()
	man, err := LoadManifest(manifestPath)
	if err != nil {
		return Result{}, err
	}
	acts, want := plan(profiles, man, env)
	res := Result{Actions: acts}
	if dryRun {
		return res, nil
	}
	for _, a := range acts {
		if err := apply(a); err != nil {
			res.Errors = append(res.Errors, fmt.Errorf("%s: %w", a, err))
		}
	}
	next := recorded(man, want)
	if !equal(man, next) {
		if err := next.Save(manifestPath); err != nil {
			return res, err
		}
	}
	return res, nil
}

// recorded is the manifest after a sync: every wanted link that is now on
// disk as the right inode, plus any old link a failed unlink left behind, so
// that the next run still knows to remove it. Only links this run wanted are
// ever added, so a session's own file can never be written in as a link.
func recorded(before Manifest, want map[string]Mirror) Manifest {
	var next Manifest
	seen := map[string]bool{}
	for dst, w := range want {
		if fi, err := os.Lstat(dst); err == nil && inode(fi) == w.Ino {
			seen[dst] = true
			next.Mirrors = append(next.Mirrors, w)
		}
	}
	for _, m := range before.Mirrors {
		if seen[m.Path] {
			continue
		}
		if fi, err := os.Lstat(m.Path); err == nil && inode(fi) == m.Ino {
			seen[m.Path] = true
			next.Mirrors = append(next.Mirrors, m)
		}
	}
	return next
}

func apply(a Action) error {
	switch a.Kind {
	case "unlink":
		err := os.Remove(a.Dst)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	case "link", "relink":
		dir := filepath.Dir(a.Dst)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		// Link under a name Claude will not read, then rename over the target,
		// so a reader never sees the name missing or half-made.
		tmp := filepath.Join(dir, fmt.Sprintf(".claude-profile-peers.%d.tmp", os.Getpid()))
		_ = os.Remove(tmp)
		if err := os.Link(a.Src, tmp); err != nil {
			return err
		}
		if err := os.Rename(tmp, a.Dst); err != nil {
			os.Remove(tmp)
			return err
		}
		return nil
	}
	return fmt.Errorf("unknown action %q", a.Kind)
}

// Clean removes every link this tool made and empties the manifest. A file the
// process environment says belongs to its own profile is never removed, even
// if the manifest lists it.
func Clean(manifestPath string, env Env, dryRun bool) ([]Action, error) {
	unlock, err := lock(manifestPath)
	if err != nil {
		return nil, err
	}
	defer unlock()
	man, err := LoadManifest(manifestPath)
	if err != nil {
		return nil, err
	}
	var acts []Action
	var keep Manifest
	for _, m := range man.Mirrors {
		fi, err := os.Lstat(m.Path)
		if err != nil || inode(fi) != m.Ino {
			continue
		}
		if pid, ok := sessionPid(filepath.Base(m.Path)); ok {
			home := filepath.Dir(filepath.Dir(m.Path))
			if o := env.Origin(pid); o != "" && filepath.Clean(o) == filepath.Clean(home) {
				continue
			}
		}
		a := Action{Kind: "unlink", Dst: m.Path}
		acts = append(acts, a)
		if dryRun {
			continue
		}
		if err := apply(a); err != nil {
			keep.Mirrors = append(keep.Mirrors, m)
		}
	}
	if dryRun {
		return acts, nil
	}
	return acts, keep.Save(manifestPath)
}
