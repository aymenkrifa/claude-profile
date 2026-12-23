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
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"claude-profile/internal/fsx"
	"claude-profile/internal/paths"
	"claude-profile/internal/profile"
)

//go:embed ui
var uiFiles embed.FS

// uiPort is fixed so that running 'ui' again finds the one already up, and so
// that notification permission, which browsers grant per address, lasts.
const uiPort = 4747

const uiHeader = "X-Claude-Profile"

func cmdUI(l paths.Layout, args []string) error {
	fs := flag.NewFlagSet("ui", flag.ExitOnError)
	port := fs.Int("port", uiPort, "port to serve on")
	monitor := fs.Bool("monitor", false, "open the full-screen monitor, in a Chromium window of its own if there is one")
	browser := fs.String("browser", "", `browser to open it with, e.g. "firefox" or "chromium --new-window" (default: the system's)`)
	noOpen := fs.Bool("no-open", false, "print the address without opening a browser")
	foreground := fs.Bool("foreground", false, "serve from this terminal until Ctrl-C instead of in the background")
	idle := fs.Duration("idle-exit", 0, "with --foreground: exit once no page has been open for this long (0: never)")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: claude-profile ui [--monitor] [--browser CMD | --no-open] [--foreground] [--port N]\n       claude-profile ui stop [--port N]")
		fs.PrintDefaults()
	}
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	base := fmt.Sprintf("http://127.0.0.1:%d", *port)
	switch {
	case fs.NArg() == 1 && fs.Arg(0) == "stop":
		if _, err := pingUI(base); err != nil {
			fmt.Println("the dashboard is not running")
			return nil
		}
		if err := stopUI(base); err != nil {
			return err
		}
		fmt.Println("dashboard stopped")
		return nil
	case fs.NArg() > 0:
		fs.Usage()
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	open := func() {
		if !*noOpen {
			showUI(l, base, *browser, *monitor)
		}
	}

	running, err := pingUI(base)
	if err == nil && running.Build != buildID() {
		// Left over from another version. One in the background is ours to
		// replace; one in somebody's terminal is not.
		if running.Background {
			if err := stopUI(base); err != nil {
				return err
			}
			err = errors.New("stopped")
			running = uiInfo{}
		} else {
			fmt.Fprintln(os.Stderr, "note: the running dashboard is another version; stop it to use this one")
		}
	}
	if err == nil && running.Build != "" {
		fmt.Printf("dashboard already running at %s\n", base)
		open()
		return nil
	}

	if !*foreground {
		if err := startUI(l, base, *port); err != nil {
			return err
		}
		fmt.Printf("dashboard at %s  (stops a minute after its last page closes)\n", base)
		open()
		return nil
	}

	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", *port))
	if errors.Is(err, syscall.EADDRINUSE) {
		return fmt.Errorf("port %d is taken by something else -- pass --port", *port)
	}
	if err != nil {
		return err
	}
	if profiles, err := profile.Discover(l); err == nil {
		for i := range profiles {
			_ = profiles[i].PruneHistory(time.Now())
		}
	}
	s := newUI(l)
	s.background = *idle > 0
	if *idle > 0 {
		go s.stopWhenIdle(*idle)
	} else {
		fmt.Printf("dashboard at %s  (Ctrl-C to stop)\n", base)
	}
	open()
	srv := &http.Server{Handler: s.handler(), ReadHeaderTimeout: 5 * time.Second}
	go func() {
		<-s.done
		time.Sleep(100 * time.Millisecond) // let the answer to 'stop' out
		srv.Close()
	}()
	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// showUI opens the page. A browser that will not start is not a failure: the
// address has been printed.
func showUI(l paths.Layout, base, browser string, monitor bool) {
	url := base
	if monitor {
		url += "/monitor"
		if bin := monitorBin(l, browser); bin != "" {
			argv := monitorArgv(l, bin, url)
			if err := os.MkdirAll(monitorData(l, bin), 0o700); err == nil && startDetached(argv) == nil {
				return
			}
		}
		fmt.Println("press F in the page for full screen")
	}
	if err := openBrowser(l, browser, url); err != nil {
		fmt.Fprintln(os.Stderr, "could not open a browser:", err)
	}
}

// startUI runs the server detached from this terminal and waits for it to answer.
func startUI(l paths.Layout, base string, port int) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(l.StateDir(), 0o700); err != nil {
		return err
	}
	logPath := filepath.Join(l.StateDir(), "ui.log")
	log, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer log.Close()
	cmd := exec.Command(self, "ui", "--foreground", "--no-open", "--idle-exit", "1m", "--port", strconv.Itoa(port))
	cmd.Stdout, cmd.Stderr = log, log
	cmd.Dir = l.Home
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	exited := make(chan struct{})
	go func() { cmd.Wait(); close(exited) }()
	for range 100 {
		select {
		case <-exited:
			out, _ := os.ReadFile(logPath)
			return errors.New(strings.TrimPrefix(strings.TrimSpace(string(out)), "claude-profile: "))
		case <-time.After(50 * time.Millisecond):
		}
		if _, err := pingUI(base); err == nil {
			return nil
		}
	}
	return fmt.Errorf("the dashboard did not answer; see %s", logPath)
}

// uiInfo is how a running dashboard identifies itself.
type uiInfo struct {
	App        string `json:"app"`
	Build      string `json:"build"`
	Background bool   `json:"background"`
}

var uiClient = &http.Client{Timeout: 2 * time.Second}

func pingUI(base string) (uiInfo, error) {
	var info uiInfo
	res, err := uiClient.Get(base + "/api/ping")
	if err != nil {
		return info, err
	}
	defer res.Body.Close()
	if err := json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&info); err != nil || info.App != "claude-profile" {
		return uiInfo{}, errors.New("not a claude-profile dashboard")
	}
	return info, nil
}

func stopUI(base string) error {
	req, err := http.NewRequest(http.MethodPost, base+"/api/stop", nil)
	if err != nil {
		return err
	}
	req.Header.Set(uiHeader, "1")
	res, err := uiClient.Do(req)
	if err != nil {
		return err
	}
	res.Body.Close()
	for range 60 {
		if _, err := pingUI(base); err != nil {
			return nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	return errors.New("the running dashboard did not stop")
}

// buildID tells one build of this program from another; the version alone is
// "dev" for every build from source.
var buildID = sync.OnceValue(func() string {
	self, err := os.Executable()
	if err != nil {
		return version
	}
	f, err := os.Open(self)
	if err != nil {
		return version
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return version
	}
	return hex.EncodeToString(h.Sum(nil)[:8])
})

type uiServer struct {
	l       paths.Layout
	claude  func() (string, error)
	refresh sync.Mutex // one refresh at a time, however many tabs ask

	mu       sync.Mutex
	failures map[string]refreshFailure
	pages    int       // open pages, each holding /api/events
	lastPage time.Time // when the last one went, or the start

	background bool
	done       chan struct{} // closed to stop
	stop       func()
}

type refreshFailure struct {
	err error
	at  time.Time
}

func newUI(l paths.Layout) *uiServer {
	done := make(chan struct{})
	return &uiServer{
		done:     done,
		stop:     sync.OnceFunc(func() { close(done) }),
		lastPage: time.Now(),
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
	styles, blocksCSS, err := blockStyles(static)
	if err != nil {
		panic(err) // so are the styles, and a test reads them
	}
	index, err := uiPage(static, styles)
	if err != nil {
		panic(err)
	}
	mux := http.NewServeMux()
	mux.Handle("GET /", http.FileServerFS(static))
	mux.Handle("GET /{$}", http.RedirectHandler("/usage", http.StatusFound))
	send := func(kind string, body []byte) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", kind+"; charset=utf-8")
			w.Write(body)
		}
	}
	page := send("text/html", index)
	mux.HandleFunc("GET /blocks.css", send("text/css", blocksCSS))
	mux.HandleFunc("GET /usage", page)
	mux.HandleFunc("GET /usage/history", page)
	mux.HandleFunc("GET /monitor", page)
	mux.HandleFunc("GET /api/ping", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, uiInfo{App: "claude-profile", Build: buildID(), Background: s.background})
	})
	mux.HandleFunc("POST /api/stop", func(w http.ResponseWriter, r *http.Request) { s.stop() })
	mux.HandleFunc("GET /api/events", s.getEvents)
	mux.HandleFunc("PUT /api/settings", s.putSettings)
	mux.HandleFunc("GET /api/usage", s.getUsage)
	mux.HandleFunc("GET /api/usage/history", s.getHistory)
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
	recordAll(profiles)
	paces := map[string]profile.Pace{}
	for i := range profiles {
		if pace, err := profiles[i].Pace(); err == nil {
			paces[profiles[i].Name] = pace
		}
	}
	out := struct {
		Version  string                  `json:"version"`
		Accounts []usageJSON             `json:"accounts"`
		Settings json.RawMessage         `json:"settings"`
		Pace     map[string]profile.Pace `json:"pace"`
	}{version, usageRows(profiles, s.failuresFor(profiles), time.Now()), s.settings(), paces}
	writeJSON(w, out)
}

// getEvents is held open by each page for as long as it exists. It carries
// nothing: the server counts these to know when nobody is left. Requests on a
// timer would not do, since browsers slow and freeze those of background tabs.
func (s *uiServer) getEvents(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.pages++
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.pages--
		s.lastPage = time.Now()
		s.mu.Unlock()
	}()
	w.Header().Set("Content-Type", "text/event-stream")
	out := http.NewResponseController(w)
	beat := time.NewTicker(20 * time.Second)
	defer beat.Stop()
	for {
		if _, err := io.WriteString(w, ": here\n\n"); err != nil || out.Flush() != nil {
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-s.done:
			return
		case <-beat.C:
		}
	}
}

func (s *uiServer) idleFor(now time.Time) time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pages > 0 {
		return 0
	}
	return now.Sub(s.lastPage)
}

func (s *uiServer) stopWhenIdle(d time.Duration) {
	for s.idleFor(time.Now()) < d {
		time.Sleep(min(d, 5*time.Second))
	}
	s.stop()
}

// The page's settings are kept here rather than in the browser, so that every
// browser, and the monitor's own window, has the same ones. What they mean is
// the page's business.
func (s *uiServer) settingsPath() string { return filepath.Join(s.l.StateDir(), "ui.json") }

func (s *uiServer) settings() json.RawMessage {
	data, err := os.ReadFile(s.settingsPath())
	if err != nil || !json.Valid(data) {
		return nil
	}
	return data
}

func (s *uiServer) putSettings(w http.ResponseWriter, r *http.Request) {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 16<<10))
	var object map[string]any
	if err != nil || json.Unmarshal(data, &object) != nil || object == nil {
		http.Error(w, "settings must be a small JSON object", http.StatusBadRequest)
		return
	}
	if err := os.MkdirAll(s.l.StateDir(), 0o700); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if err := fsx.WriteAtomic(s.settingsPath(), data); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

// getHistory answers with every account's readings of the last ?days=.
func (s *uiServer) getHistory(w http.ResponseWriter, r *http.Request) {
	days, err := strconv.Atoi(r.URL.Query().Get("days"))
	if err != nil || days < 1 || days > 90 {
		http.Error(w, "days must be 1 to 90", http.StatusBadRequest)
		return
	}
	profiles, err := profile.Discover(s.l)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	out := map[string][]profile.Reading{}
	for i := range profiles {
		h, err := profiles[i].History(time.Now().AddDate(0, 0, -days))
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		out[profiles[i].Name] = h
	}
	writeJSON(w, out)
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
