package peers

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"claude-profile/internal/paths"
	"claude-profile/internal/profile"
)

const hash = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

type fixture struct {
	t        *testing.T
	l        paths.Layout
	man      string
	live     map[int]bool
	origins  map[int]string
	profiles []profile.Profile
}

func newFixture(t *testing.T) *fixture {
	l := paths.Layout{Home: t.TempDir()}
	return &fixture{t: t, l: l, man: filepath.Join(l.Home, "state", "peers.json"),
		live: map[int]bool{}, origins: map[int]string{}}
}

func (f *fixture) env() Env {
	return Env{
		Alive:  func(pid int) bool { return f.live[pid] },
		Origin: func(pid int) string { return f.origins[pid] },
	}
}

func (f *fixture) profile(name string, groups ...string) {
	p := profile.Profile{Name: name, Dir: f.l.ConfigDir(name), Class: "work", Groups: groups}
	if err := p.WriteMarker(); err != nil {
		f.t.Fatal(err)
	}
	f.reload()
}

func (f *fixture) reload() {
	ps, err := profile.Discover(f.l)
	if err != nil {
		f.t.Fatal(err)
	}
	f.profiles = ps
}

// session writes a live session's two files into a profile, as Claude does.
func (f *fixture) session(name string, pid int, withOrigin bool) {
	dir := filepath.Join(f.l.ConfigDir(name), "sessions")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		f.t.Fatal(err)
	}
	p := strconv.Itoa(pid)
	write(f.t, filepath.Join(dir, p+".json"), `{"pid":`+p+`,"name":"`+name+`-s","status":"busy"}`)
	write(f.t, filepath.Join(dir, p+"."+hash+".key"), `{"peerToken":"t"}`)
	f.live[pid] = true
	if withOrigin {
		f.origins[pid] = f.l.ConfigDir(name)
	}
}

func (f *fixture) sync() Result {
	res, err := Sync(f.profiles, f.man, f.env(), false)
	if err != nil {
		f.t.Fatal(err)
	}
	for _, e := range res.Errors {
		f.t.Error(e)
	}
	return res
}

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func names(t *testing.T, dir string) string {
	t.Helper()
	ents, _ := os.ReadDir(dir)
	var out []string
	for _, e := range ents {
		out = append(out, e.Name())
	}
	return strings.Join(out, " ")
}

func sameFile(t *testing.T, a, b string) bool {
	t.Helper()
	fa, err1 := os.Stat(a)
	fb, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(fa, fb)
}

func TestLinksOnlyWithinAGroup(t *testing.T) {
	for _, withOrigin := range []bool{true, false} {
		t.Run("origin="+strconv.FormatBool(withOrigin), func(t *testing.T) {
			f := newFixture(t)
			f.profile("a", "uni")
			f.profile("b", "uni", "work")
			f.profile("c", "work")
			f.profile("d") // in no group
			f.session("a", 100, withOrigin)

			f.sync()
			src := filepath.Join(f.l.ConfigDir("a"), "sessions", "100.json")
			if !sameFile(t, src, filepath.Join(f.l.ConfigDir("b"), "sessions", "100.json")) {
				t.Errorf("b should hold a hardlink to a's record; b has %q", names(t, filepath.Join(f.l.ConfigDir("b"), "sessions")))
			}
			if !sameFile(t, filepath.Join(f.l.ConfigDir("a"), "sessions", "100."+hash+".key"),
				filepath.Join(f.l.ConfigDir("b"), "sessions", "100."+hash+".key")) {
				t.Error("b should hold a hardlink to a's key")
			}
			// Not transitive: c shares a group with b, not with a.
			for _, other := range []string{"c", "d"} {
				if n := names(t, filepath.Join(f.l.ConfigDir(other), "sessions")); n != "" {
					t.Errorf("%s should see nothing of a, has %q", other, n)
				}
			}
			// A second run is a no-op: b's link must not be mistaken for b's own
			// session and pushed on to c.
			if res := f.sync(); len(res.Actions) != 0 {
				t.Errorf("second sync did %v, want nothing", res.Actions)
			}
			if n := names(t, filepath.Join(f.l.ConfigDir("c"), "sessions")); n != "" {
				t.Errorf("c gained %q on the second run", n)
			}
		})
	}
}

func TestLiveRewriteIsSeen(t *testing.T) {
	f := newFixture(t)
	f.profile("a", "g")
	f.profile("b", "g")
	f.session("a", 100, true)
	f.sync()
	src := filepath.Join(f.l.ConfigDir("a"), "sessions", "100.json")
	// Claude rewrites the record in place (writeFile, same inode).
	fh, err := os.OpenFile(src, os.O_WRONLY|os.O_TRUNC, 0)
	if err != nil {
		t.Fatal(err)
	}
	fh.WriteString(`{"status":"idle"}`)
	fh.Close()
	got, _ := os.ReadFile(filepath.Join(f.l.ConfigDir("b"), "sessions", "100.json"))
	if string(got) != `{"status":"idle"}` {
		t.Errorf("link reads %q after an in-place rewrite", got)
	}
}

func TestReplacedFileIsRelinked(t *testing.T) {
	f := newFixture(t)
	f.profile("a", "g")
	f.profile("b", "g")
	f.session("a", 100, true)
	f.sync()
	// An atomic replace gives the session's file a new inode.
	src := filepath.Join(f.l.ConfigDir("a"), "sessions", "100.json")
	tmp := src + ".new"
	write(t, tmp, `{"v":2}`)
	if err := os.Rename(tmp, src); err != nil {
		t.Fatal(err)
	}
	res := f.sync()
	if len(res.Actions) != 1 || res.Actions[0].Kind != "relink" {
		t.Fatalf("actions = %v, want one relink", res.Actions)
	}
	if !sameFile(t, src, filepath.Join(f.l.ConfigDir("b"), "sessions", "100.json")) {
		t.Error("link was not moved to the new file")
	}
}

func TestEndedSessionIsUnlinked(t *testing.T) {
	for _, how := range []string{"exit", "crash"} {
		t.Run(how, func(t *testing.T) {
			f := newFixture(t)
			f.profile("a", "g")
			f.profile("b", "g")
			f.session("a", 100, true)
			f.sync()
			if how == "exit" {
				// A clean exit removes the session's own files.
				os.Remove(filepath.Join(f.l.ConfigDir("a"), "sessions", "100.json"))
				os.Remove(filepath.Join(f.l.ConfigDir("a"), "sessions", "100."+hash+".key"))
			}
			delete(f.live, 100)
			f.sync()
			if n := names(t, filepath.Join(f.l.ConfigDir("b"), "sessions")); n != "" {
				t.Errorf("b still holds %q", n)
			}
			if how == "crash" {
				// The crashed session's own files are Claude's to sweep, not ours.
				if n := names(t, filepath.Join(f.l.ConfigDir("a"), "sessions")); !strings.Contains(n, "100.json") {
					t.Errorf("a's own files were touched: %q", n)
				}
			}
		})
	}
}

func TestLeavingAGroupUnlinks(t *testing.T) {
	f := newFixture(t)
	f.profile("a", "g")
	f.profile("b", "g")
	f.session("a", 100, true)
	f.sync()
	f.profile("b") // leaves g
	f.sync()
	if n := names(t, filepath.Join(f.l.ConfigDir("b"), "sessions")); n != "" {
		t.Errorf("b still holds %q after leaving the group", n)
	}
}

func TestForeignFilesUntouched(t *testing.T) {
	f := newFixture(t)
	f.profile("a", "g")
	f.profile("b", "g")
	f.session("a", 100, true)
	dir := filepath.Join(f.l.ConfigDir("b"), "sessions")
	os.MkdirAll(dir, 0o700)
	write(t, filepath.Join(dir, ".fleetview-heartbeat"), "")
	write(t, filepath.Join(dir, "100.json"), `{"not":"ours"}`) // a name someone else holds
	f.sync()
	got, _ := os.ReadFile(filepath.Join(dir, "100.json"))
	if string(got) != `{"not":"ours"}` {
		t.Errorf("overwrote a file this tool did not make: %q", got)
	}
	acts, err := Clean(f.man, f.env(), false)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range acts {
		if strings.HasSuffix(a.Dst, "100.json") || strings.HasSuffix(a.Dst, "heartbeat") {
			t.Errorf("clean removed %s", a.Dst)
		}
	}
}

func TestCleanAndDryRun(t *testing.T) {
	f := newFixture(t)
	f.profile("a", "g")
	f.profile("b", "g")
	f.session("a", 100, true)
	res, err := Sync(f.profiles, f.man, f.env(), true)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Actions) != 2 {
		t.Errorf("dry run planned %v, want 2 links", res.Actions)
	}
	if n := names(t, filepath.Join(f.l.ConfigDir("b"), "sessions")); n != "" {
		t.Errorf("dry run made %q", n)
	}
	f.sync()
	if _, err := Clean(f.man, f.env(), false); err != nil {
		t.Fatal(err)
	}
	if n := names(t, filepath.Join(f.l.ConfigDir("b"), "sessions")); n != "" {
		t.Errorf("clean left %q", n)
	}
	if n := names(t, filepath.Join(f.l.ConfigDir("a"), "sessions")); !strings.Contains(n, "100.json") {
		t.Errorf("clean touched the session's own files: %q", n)
	}
}

// A lost manifest on a platform that cannot read process environments: a link
// is indistinguishable from its file, and must not be pushed on to a group the
// session's own profile is not in.
func TestLostManifestDoesNotLeak(t *testing.T) {
	f := newFixture(t)
	f.profile("a", "uni")
	f.profile("b", "uni", "work")
	f.profile("c", "work")
	f.session("a", 100, false)
	f.sync()
	os.Remove(f.man)
	f.sync()
	if n := names(t, filepath.Join(f.l.ConfigDir("c"), "sessions")); n != "" {
		t.Errorf("c gained %q after the manifest was lost", n)
	}
	if n := names(t, filepath.Join(f.l.ConfigDir("a"), "sessions")); !strings.Contains(n, "100.json") {
		t.Errorf("a's own files were removed: %q", n)
	}
}
