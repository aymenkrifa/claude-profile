package main

import (
	"io"
	"os"
	"strings"
	"testing"

	"claude-profile/internal/paths"
	"claude-profile/internal/profile"
)

func lsOutput(t *testing.T, l paths.Layout) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	err = cmdLs(l, nil)
	os.Stdout = old
	w.Close()
	out, _ := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func TestLsGroupsColumn(t *testing.T) {
	l := paths.Layout{Home: t.TempDir()}
	for _, p := range []*profile.Profile{
		{Name: "a", Dir: l.ConfigDir("a"), Class: "work"},
		{Name: "b", Dir: l.ConfigDir("b"), Class: "work"},
	} {
		if err := p.WriteMarker(); err != nil {
			t.Fatal(err)
		}
	}
	if out := lsOutput(t, l); strings.Contains(out, "GROUPS") {
		t.Errorf("GROUPS shown with no groups in use:\n%s", out)
	}
	b, _ := profile.Load(l, "b")
	b.Groups = []string{"uni", "work"}
	if err := b.WriteMarker(); err != nil {
		t.Fatal(err)
	}
	out := lsOutput(t, l)
	if !strings.Contains(out, "GROUPS") || !strings.Contains(out, "uni,work") {
		t.Errorf("groups missing from ls:\n%s", out)
	}
	for _, line := range strings.Split(out, "\n") {
		if f := strings.Fields(line); len(f) > 2 && f[0] == "a" && f[2] != "-" {
			t.Errorf("a profile in no group should show '-', got %q", line)
		}
	}
}
