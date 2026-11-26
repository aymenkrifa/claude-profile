package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"claude-profile/internal/fsx"
	"claude-profile/internal/paths"
	"claude-profile/internal/peers"
	"claude-profile/internal/profile"
)

const peersUsage = `usage: claude-profile peers <command>

Peer groups let Claude Code sessions in different profiles find each other
with ListAgents / SendMessage, the way sessions in one profile already do. Two
profiles see each other's sessions only if they share a group; a profile can
be in several, and it is not transitive. Nothing is linked until a group
exists: class plays no part.

  ls                              groups, members, live sessions, who sees them
  join <group> <profile>...       add profiles to a group (creates it)
  leave <group> <profile>...      take profiles out of a group
  sync [--watch] [--dry-run]      link sessions into their groups' profiles
                                  once, or keep doing it (--interval, default 1s)
  clean [--dry-run]               remove every link this tool made
  service install|uninstall       run 'sync --watch' as a systemd user service

Groups decide who is listed where, not who can connect: any process of this
user can reach any session's socket. A session linked into another profile
can be asked to do work by that profile's sessions.
`

func cmdPeers(l paths.Layout, args []string) error {
	if len(args) == 0 {
		return peersLs(l)
	}
	rest := args[1:]
	switch args[0] {
	case "ls", "list", "status":
		return peersLs(l)
	case "join", "connect":
		return peersMembership(l, rest, true)
	case "leave", "disconnect":
		return peersMembership(l, rest, false)
	case "sync":
		return peersSync(l, rest)
	case "clean":
		return peersClean(l, rest)
	case "service":
		return peersService(l, rest)
	case "-h", "--help", "help":
		fmt.Print(peersUsage)
		return nil
	}
	return fmt.Errorf("unknown peers command %q\n\n%s", args[0], peersUsage)
}

func peersLs(l paths.Layout) error {
	profiles, err := profile.Discover(l)
	if err != nil {
		return err
	}
	groups := map[string][]string{}
	for _, p := range profiles {
		for _, g := range p.Groups {
			groups[g] = append(groups[g], p.Name)
		}
	}
	if len(groups) == 0 {
		fmt.Println("no peer groups -- claude-profile peers join <group> <profile> <profile>...")
	} else {
		names := make([]string, 0, len(groups))
		for g := range groups {
			names = append(names, g)
		}
		sort.Strings(names)
		w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "GROUP\tMEMBERS")
		for _, g := range names {
			fmt.Fprintf(w, "%s\t%s\n", g, strings.Join(groups[g], ", "))
		}
		w.Flush()
	}

	man, err := peers.LoadManifest(l.PeersManifest())
	if err != nil {
		return err
	}
	sessions := peers.Native(profiles, man, peers.System())
	byName := map[string]profile.Profile{}
	for _, p := range profiles {
		byName[p.Name] = p
	}
	fmt.Println()
	if len(sessions) == 0 {
		fmt.Println("no live sessions")
	} else {
		w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "PROFILE\tSESSION\tPID\tLISTED IN")
		for _, s := range sessions {
			var seen []string
			for _, q := range peers.Neighbours(byName[s.Profile], profiles) {
				mark := ""
				if !linked(s, q) {
					mark = " (not yet)"
				}
				seen = append(seen, q.Name+mark)
			}
			listed := strings.Join(seen, ", ")
			if listed == "" {
				listed = "-"
			}
			fmt.Fprintf(w, "%s\t%s\t%d\t%s\n", s.Profile, s.Name(), s.Pid, listed)
		}
		w.Flush()
	}
	fmt.Println()
	fmt.Println("service:", serviceState(l))
	return nil
}

// linked reports whether every file of s is already linked into q.
func linked(s peers.Session, q profile.Profile) bool {
	for _, f := range s.Files {
		a, err1 := os.Stat(f)
		b, err2 := os.Stat(filepath.Join(peers.SessionsDir(q), filepath.Base(f)))
		if err1 != nil || err2 != nil || !os.SameFile(a, b) {
			return false
		}
	}
	return true
}

func peersMembership(l paths.Layout, args []string, join bool) error {
	verb := map[bool]string{true: "join", false: "leave"}[join]
	if len(args) < 2 {
		return fmt.Errorf("usage: claude-profile peers %s <group> <profile>...", verb)
	}
	group := args[0]
	if err := profile.ValidateGroup(group); err != nil {
		return err
	}
	var ps []*profile.Profile
	for _, name := range args[1:] {
		p, err := profile.Load(l, name)
		if err != nil {
			return err
		}
		ps = append(ps, p)
	}
	for _, p := range ps {
		switch {
		case join && !p.InGroup(group):
			p.Groups = profile.ParseGroups(strings.Join(append(p.Groups, group), ","))
		case !join && p.InGroup(group):
			var keep []string
			for _, g := range p.Groups {
				if g != group {
					keep = append(keep, g)
				}
			}
			p.Groups = keep
		default:
			continue
		}
		if err := p.WriteMarker(); err != nil {
			return err
		}
		fmt.Printf("%s: groups=%s\n", p.Name, strings.Join(p.Groups, ","))
	}
	if serviceState(l) == "running" {
		fmt.Println("the service applies this within a second")
	} else {
		fmt.Println("links are made by 'claude-profile peers sync' -- or keep them in step with 'claude-profile peers service install'")
	}
	return nil
}

func peersSync(l paths.Layout, args []string) error {
	fs := flag.NewFlagSet("peers sync", flag.ExitOnError)
	watch := fs.Bool("watch", false, "keep syncing until stopped; remove every link on exit")
	interval := fs.Duration("interval", time.Second, "how often --watch looks")
	dry := fs.Bool("dry-run", false, "print what would change, change nothing")
	quiet := fs.Bool("q", false, "print nothing when nothing changed")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	env := peers.System()
	once := func() error {
		profiles, err := profile.Discover(l)
		if err != nil {
			return err
		}
		res, err := peers.Sync(profiles, l.PeersManifest(), env, *dry)
		if err != nil {
			return err
		}
		prefix := ""
		if *dry {
			prefix = "would "
		}
		for _, a := range res.Actions {
			fmt.Println(prefix + a.String())
		}
		for _, e := range res.Errors {
			fmt.Fprintln(os.Stderr, "claude-profile peers:", e)
		}
		if len(res.Actions) == 0 && !*watch && !*quiet {
			fmt.Println("in step")
		}
		return nil
	}
	if !*watch {
		return once()
	}
	if *dry {
		return errors.New("--watch and --dry-run do not mix")
	}
	if *interval < 100*time.Millisecond {
		return fmt.Errorf("--interval %s is too short", *interval)
	}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	tick := time.NewTicker(*interval)
	defer tick.Stop()
	for {
		if err := once(); err != nil {
			// A profile mid-rename or a full disk: say so and try again next
			// tick rather than leave every link unmanaged.
			fmt.Fprintln(os.Stderr, "claude-profile peers:", err)
		}
		select {
		case <-stop:
			acts, err := peers.Clean(l.PeersManifest(), env, false)
			for _, a := range acts {
				fmt.Println(a)
			}
			return err
		case <-tick.C:
		}
	}
}

func peersClean(l paths.Layout, args []string) error {
	fs := flag.NewFlagSet("peers clean", flag.ExitOnError)
	dry := fs.Bool("dry-run", false, "print what would be removed, remove nothing")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if !*dry && serviceState(l) == "running" {
		fmt.Println("note: the service is running and will link the sessions again -- 'claude-profile peers service uninstall' to stop it")
	}
	acts, err := peers.Clean(l.PeersManifest(), peers.System(), *dry)
	prefix := ""
	if *dry {
		prefix = "would "
	}
	for _, a := range acts {
		fmt.Println(prefix + a.String())
	}
	if len(acts) == 0 {
		fmt.Println("no links to remove")
	}
	return err
}

// serviceState is "running", "stopped" or "not installed" -- or, off Linux,
// says there is no service to have.
func serviceState(l paths.Layout) string {
	if runtime.GOOS != "linux" {
		return "none on " + runtime.GOOS + " (run 'claude-profile peers sync --watch')"
	}
	if !fsx.Exists(l.PeersUnit()) {
		return "not installed"
	}
	if exec.Command("systemctl", "--user", "is-active", "--quiet", paths.PeersUnitName).Run() == nil {
		return "running"
	}
	return "stopped"
}

func peersService(l paths.Layout, args []string) error {
	if runtime.GOOS != "linux" {
		return fmt.Errorf("no service manager support on %s yet: run 'claude-profile peers sync --watch' instead", runtime.GOOS)
	}
	if len(args) != 1 {
		return errors.New("usage: claude-profile peers service install|uninstall")
	}
	systemctl := func(a ...string) error {
		cmd := exec.Command("systemctl", append([]string{"--user"}, a...)...)
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		return cmd.Run()
	}
	switch args[0] {
	case "install":
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		if exe, err = filepath.EvalSymlinks(exe); err != nil {
			return err
		}
		unit := fmt.Sprintf(`# Written by 'claude-profile peers service install'.
[Unit]
Description=claude-profile peers: list Claude Code sessions across profile groups

[Service]
ExecStart=%s peers sync --watch -q
Restart=always
RestartSec=2

[Install]
WantedBy=default.target
`, strconv.Quote(exe))
		if err := os.MkdirAll(filepath.Dir(l.PeersUnit()), 0o755); err != nil {
			return err
		}
		if err := fsx.WriteAtomic(l.PeersUnit(), []byte(unit)); err != nil {
			return err
		}
		if err := systemctl("daemon-reload"); err != nil {
			return err
		}
		if err := systemctl("enable", "--now", paths.PeersUnitName); err != nil {
			return err
		}
		// A reinstall over a running service must pick up the new binary.
		if err := systemctl("restart", paths.PeersUnitName); err != nil {
			return err
		}
		fmt.Printf("installed %s, running %s\n", l.PeersUnit(), exe)
		return nil
	case "uninstall", "remove":
		if fsx.Exists(l.PeersUnit()) {
			// Stopping it removes its links on the way out.
			_ = systemctl("disable", "--now", paths.PeersUnitName)
			if err := os.Remove(l.PeersUnit()); err != nil {
				return err
			}
			_ = systemctl("daemon-reload")
		}
		acts, err := peers.Clean(l.PeersManifest(), peers.System(), false)
		for _, a := range acts {
			fmt.Println(a)
		}
		fmt.Println("service removed")
		return err
	}
	return fmt.Errorf("unknown service command %q: install or uninstall", args[0])
}
