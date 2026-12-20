// Package ui is the web page behind the Tally Agent window. It is served by the background agent on this computer only (127.0.0.1) and can
// be opened only with the key in ui.key, which only Administrators can read.
package ui

import (
	"context"
	"crypto/subtle"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/mirzasaikatahmmed/tally-agent/internal/config"
	"github.com/mirzasaikatahmmed/tally-agent/internal/status"
	"github.com/mirzasaikatahmmed/tally-agent/internal/syncer"
	"github.com/mirzasaikatahmmed/tally-agent/internal/tally"
	"github.com/mirzasaikatahmmed/tally-agent/internal/updater"
)

//go:embed index.html
var page []byte

//go:embed logo.png
var logo []byte

const (
	cookieName = "tally_agent_ui"
	guardHdr   = "X-Tally-Agent"
)

var addressPattern = regexp.MustCompile(`^[A-Za-z0-9.\-]+:\d{1,5}$`)

// Releases is the part of the updater the window uses.
type Releases interface {
	Latest(ctx context.Context) (updater.Info, error)
	CheckAndApply(ctx context.Context) (string, error)
}

// Deps is everything the window needs from the running agent.
type Deps struct {
	Store        *config.Store
	Status       *status.Tracker
	Log          *status.LogBook
	Tally        *tally.Client
	Releases     Releases
	Key          string
	Port         int
	Restart      func()
	StopSync     func() bool
	RestartDelay time.Duration
}

type server struct {
	Deps
	testing sync.Mutex
	hosts   map[string]bool
}

// New returns the handler for the window's page and its JSON API.
func New(d Deps) http.Handler {
	if d.RestartDelay == 0 {
		d.RestartDelay = 600 * time.Millisecond
	}
	s := &server{Deps: d, hosts: map[string]bool{fmt.Sprintf("127.0.0.1:%d", d.Port): true, fmt.Sprintf("localhost:%d", d.Port): true}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) })
	mux.HandleFunc("GET /icon.png", s.icon)
	mux.HandleFunc("GET /favicon.ico", s.icon)
	mux.HandleFunc("GET /{$}", s.index)
	mux.HandleFunc("GET /api/status", s.statusHandler)
	mux.HandleFunc("PUT /api/settings", s.saveSettings)
	mux.HandleFunc("GET /api/log", s.logHandler)
	mux.HandleFunc("POST /api/tally/test", s.tallyTest)
	mux.HandleFunc("POST /api/update/check", s.updateCheck)
	mux.HandleFunc("POST /api/update/apply", s.updateApply)
	mux.HandleFunc("POST /api/sync/stop", s.stopSync)
	mux.HandleFunc("POST /api/restart", s.restart)
	return s.guard(mux)
}

// Listen claims the window's port on 127.0.0.1. Only one agent can hold it, which is also how a second agent on the computer is noticed.
func Listen(port int) (net.Listener, error) {
	listener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return nil, fmt.Errorf("the window's port %d is not available: %w", port, err)
	}
	return listener, nil
}

// AgentAnswers reports whether a Tally Agent already serves its window on port.
func AgentAnswers(port int) bool {
	client := &http.Client{Timeout: 2 * time.Second}
	res, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/healthz", port))
	if err != nil {
		return false
	}
	defer res.Body.Close()
	body := make([]byte, 16)
	n, _ := res.Body.Read(body)
	return res.StatusCode == http.StatusOK && strings.TrimSpace(string(body[:n])) == "ok"
}

// Serve serves the window on listener until ctx ends.
func Serve(ctx context.Context, d Deps, listener net.Listener) error {
	srv := &http.Server{Handler: New(d), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		stop, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(stop)
	}()
	if err := srv.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// guard allows only this computer's own address (so a web page cannot reach the agent through DNS tricks), the right key, and, for
// changes, a header that other web sites cannot add.
func (s *server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.hosts[r.Host] {
			http.Error(w, "not allowed", http.StatusForbidden)
			return
		}
		if r.URL.Path == "/healthz" || r.URL.Path == "/icon.png" || r.URL.Path == "/favicon.ico" {
			next.ServeHTTP(w, r)
			return
		}
		if key := r.URL.Query().Get("key"); key != "" {
			if !s.validKey(key) {
				http.Error(w, "wrong key", http.StatusUnauthorized)
				return
			}
			http.SetCookie(w, &http.Cookie{Name: cookieName, Value: key, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		cookie, err := r.Cookie(cookieName)
		if err != nil || !s.validKey(cookie.Value) {
			http.Error(w, "Open Tally Agent from its Desktop or Start menu shortcut.", http.StatusUnauthorized)
			return
		}
		if r.Method != http.MethodGet && r.Header.Get(guardHdr) != "1" {
			http.Error(w, "not allowed", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *server) validKey(candidate string) bool {
	return s.Key != "" && subtle.ConstantTimeCompare([]byte(candidate), []byte(s.Key)) == 1
}

func (s *server) icon(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	_, _ = w.Write(logo)
}

func (s *server) index(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(page)
}

type settingsView struct {
	ERPURL      string `json:"erpUrl"`
	TokenSet    bool   `json:"tokenSet"`
	BooksFrom   string `json:"booksFrom"`
	PollSeconds int    `json:"pollSeconds"`
	AutoUpdate  bool   `json:"autoUpdate"`
	UpdateRepo  string `json:"updateRepo"`
}

type statusView struct {
	status.Snapshot
	Settings settingsView `json:"settings"`
}

func view(cfg config.Config) settingsView {
	return settingsView{ERPURL: cfg.ERPURL, TokenSet: cfg.AgentToken != "", BooksFrom: cfg.BooksFrom, PollSeconds: cfg.PollSeconds, AutoUpdate: *cfg.AutoUpdate, UpdateRepo: cfg.UpdateRepo}
}

func (s *server) statusHandler(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, statusView{Snapshot: s.Status.Snapshot(), Settings: view(s.Store.Get())})
}

// settingsChange holds only the fields the window wants to change. The secret is never sent back to the window; an empty one keeps the old.
type settingsChange struct {
	ERPURL      *string `json:"erpUrl"`
	AgentToken  *string `json:"agentToken"`
	BooksFrom   *string `json:"booksFrom"`
	PollSeconds *int    `json:"pollSeconds"`
	AutoUpdate  *bool   `json:"autoUpdate"`
}

func (s *server) saveSettings(w http.ResponseWriter, r *http.Request) {
	var change settingsChange
	if !readJSON(w, r, &change) {
		return
	}
	next := s.Store.Get()
	if change.ERPURL != nil {
		next.ERPURL = *change.ERPURL
	}
	if change.AgentToken != nil && strings.TrimSpace(*change.AgentToken) != "" {
		next.AgentToken = *change.AgentToken
	}
	if change.BooksFrom != nil {
		next.BooksFrom = *change.BooksFrom
	}
	if change.PollSeconds != nil {
		next.PollSeconds = *change.PollSeconds
	}
	if change.AutoUpdate != nil {
		next.AutoUpdate = change.AutoUpdate
	}
	if err := s.Store.Update(next); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, view(s.Store.Get()))
}

func (s *server) logHandler(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"lines": s.Log.Tail(300)})
}

type tallyRequest struct {
	Address string `json:"address"`
	From    string `json:"from"`
}

// tallyTest reads Tally once: the groups and ledgers, or, when a start date is given, a month of vouchers as well. Tally is fragile, so it
// never runs next to a Sync or another test.
func (s *server) tallyTest(w http.ResponseWriter, r *http.Request) {
	var req tallyRequest
	if !readJSON(w, r, &req) {
		return
	}
	address := strings.TrimSpace(req.Address)
	if address == "" {
		address = s.Status.Snapshot().TallyAddress
	}
	if address == "" {
		address = "127.0.0.1:9000"
	}
	if !addressPattern.MatchString(address) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "The Tally address must look like 127.0.0.1:9000."})
		return
	}
	if s.Status.Running() || !s.testing.TryLock() {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "Tally is busy: wait for the Sync or the other test to finish."})
		return
	}
	defer s.testing.Unlock()
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
	defer cancel()
	var lines []string
	var err error
	if from := strings.TrimSpace(req.From); from != "" {
		lines, err = syncer.Check(ctx, s.Tally, address, from)
	} else {
		var masters tally.Masters
		if masters, err = syncer.ReadMasters(ctx, s.Tally, address); err == nil {
			lines = []string{fmt.Sprintf("Tally at %s answered: %d groups, %d ledgers.", address, len(masters.Groups), len(masters.Ledgers))}
		}
	}
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "address": address, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "address": address, "lines": lines})
}

func (s *server) updateCheck(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	info, err := s.Releases.Latest(ctx)
	if err != nil {
		s.Status.SetUpdate(status.UpdateState{Error: err.Error()})
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	s.Status.SetUpdate(status.UpdateState{Latest: info.Tag, Newer: info.Newer, Notes: info.Notes})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "latest": info.Tag, "newer": info.Newer, "notes": info.Notes})
}

func (s *server) updateApply(w http.ResponseWriter, r *http.Request) {
	if s.Status.Running() {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "A Sync is running. Update when it has finished."})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Minute)
	defer cancel()
	installed, err := s.Releases.CheckAndApply(ctx)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if installed == "" {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "installed": ""})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "installed": installed, "restarting": true})
	time.AfterFunc(s.RestartDelay, s.Restart)
}

func (s *server) stopSync(w http.ResponseWriter, _ *http.Request) {
	if !s.Status.Running() || s.StopSync == nil || !s.StopSync() {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "No Sync is running."})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *server) restart(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Force bool `json:"force"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if s.Status.Running() && !req.Force {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "A Sync is running. Restarting now would stop it."})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "restarting": true})
	time.AfterFunc(s.RestartDelay, s.Restart)
}

func readJSON(w http.ResponseWriter, r *http.Request, into any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := json.NewDecoder(r.Body).Decode(into); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "The request was not understood."})
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, code int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(body)
}
