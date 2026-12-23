package main

// ui: the dashboard, a page served from this machine for as long as the command
// runs. The page's files are embedded, so the binary stays the whole install.
//
// Anything that can open a socket here could reach it -- which includes every
// website open in the browser. Three things keep those out: it listens on
// loopback only, it answers only to a loopback Host (a hostile name pointed at
// 127.0.0.1 still sends its own), and whatever starts work needs a header that
// another origin cannot send without a preflight nobody here answers.

import (
	"embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"

	"claude-profile/internal/paths"
	"claude-profile/internal/profile"
)

//go:embed ui
var uiFiles embed.FS

// uiPort is fixed because the browser files the page's settings under its
// address: a new port each run would forget them.
const uiPort = 4747

const uiHeader = "X-Claude-Profile"

func cmdUI(l paths.Layout, args []string) error {
	fs := flag.NewFlagSet("ui", flag.ExitOnError)
	port := fs.Int("port", uiPort, "port to serve on; settings are kept per port")
	noOpen := fs.Bool("no-open", false, "print the address without opening a browser")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: claude-profile ui [--port N] [--no-open]")
		fs.PrintDefaults()
	}
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", *port))
	if errors.Is(err, syscall.EADDRINUSE) {
		return fmt.Errorf("port %d is taken -- if the dashboard is already running, open http://127.0.0.1:%d; otherwise pass --port", *port, *port)
	}
	if err != nil {
		return err
	}
	url := "http://" + ln.Addr().String()
	fmt.Printf("dashboard at %s  (Ctrl-C to stop)\n", url)
	if !*noOpen {
		if err := openURL(l, url); err != nil {
			fmt.Fprintln(os.Stderr, "could not open a browser:", err)
		}
	}
	srv := &http.Server{Handler: newUI(l).handler(), ReadHeaderTimeout: 5 * time.Second}
	return srv.Serve(ln)
}

// openURL hands a URL to the system opener without waiting on the browser.
func openURL(l paths.Layout, url string) error {
	opener := "xdg-open"
	if l.Darwin() {
		opener = "open"
	}
	cmd := exec.Command(opener, url)
	// Its own session, so Ctrl-C here does not reach a browser it started.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	return nil
}

type uiServer struct {
	l       paths.Layout
	claude  func() (string, error)
	refresh sync.Mutex // one refresh at a time, however many tabs ask

	mu       sync.Mutex
	failures map[string]refreshFailure
}

type refreshFailure struct {
	err error
	at  time.Time
}

func newUI(l paths.Layout) *uiServer {
	return &uiServer{
		l:        l,
		claude:   func() (string, error) { return exec.LookPath("claude") },
		failures: map[string]refreshFailure{},
	}
}

func (s *uiServer) handler() http.Handler {
	static, err := fs.Sub(uiFiles, "ui")
	if err != nil {
		panic(err) // the directory is compiled in
	}
	mux := http.NewServeMux()
	mux.Handle("GET /", http.FileServerFS(static))
	mux.HandleFunc("GET /api/usage", s.getUsage)
	mux.HandleFunc("POST /api/usage/refresh", s.postRefresh)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !loopbackHost(r.Host) {
			http.Error(w, "this dashboard only answers to 127.0.0.1 or localhost", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Header.Get(uiHeader) == "" {
			http.Error(w, "missing "+uiHeader+" header", http.StatusForbidden)
			return
		}
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Cache-Control", "no-store")
		mux.ServeHTTP(w, r)
	})
}

func loopbackHost(hostport string) bool {
	host, _, err := net.SplitHostPort(hostport)
	if err != nil {
		host = hostport
	}
	return host == "127.0.0.1" || host == "localhost"
}

func (s *uiServer) getUsage(w http.ResponseWriter, r *http.Request) {
	profiles, err := profile.Discover(s.l)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	out := struct {
		Version  string      `json:"version"`
		Accounts []usageJSON `json:"accounts"`
	}{version, usageRows(profiles, s.failuresFor(profiles), time.Now())}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(out)
}

// failuresFor recalls the last refresh's errors, so they outlive the response
// that reported them. One is dropped once Claude Code has fetched since.
func (s *uiServer) failuresFor(profiles []profile.Profile) []error {
	s.mu.Lock()
	defer s.mu.Unlock()
	errs := make([]error, len(profiles))
	for i := range profiles {
		f, ok := s.failures[profiles[i].Name]
		if !ok {
			continue
		}
		if u := profiles[i].Usage(); u != nil && u.FetchedAt.After(f.at) {
			delete(s.failures, profiles[i].Name)
			continue
		}
		errs[i] = f.err
	}
	return errs
}

// postRefresh refreshes the accounts named by ?profile=, or all of them, and
// answers as getUsage does.
func (s *uiServer) postRefresh(w http.ResponseWriter, r *http.Request) {
	profiles, err := profile.Discover(s.l)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if names := r.URL.Query()["profile"]; len(names) > 0 {
		want := map[string]bool{}
		for _, n := range names {
			want[n] = true
		}
		var some []profile.Profile
		for _, p := range profiles {
			if want[p.Name] {
				some = append(some, p)
			}
		}
		profiles = some
	}
	bin, err := s.claude()
	if err != nil {
		http.Error(w, "claude not found on PATH", http.StatusInternalServerError)
		return
	}

	s.refresh.Lock()
	errs := refreshAll(bin, profiles)
	s.refresh.Unlock()

	s.mu.Lock()
	for i, err := range errs {
		if err != nil {
			s.failures[profiles[i].Name] = refreshFailure{err, time.Now()}
		} else {
			delete(s.failures, profiles[i].Name)
		}
	}
	s.mu.Unlock()
	s.getUsage(w, r)
}
