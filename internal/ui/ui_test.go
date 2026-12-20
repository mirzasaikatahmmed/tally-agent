package ui

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mirzasaikatahmmed/tally-agent/internal/config"
	"github.com/mirzasaikatahmmed/tally-agent/internal/status"
	"github.com/mirzasaikatahmmed/tally-agent/internal/tally"
	"github.com/mirzasaikatahmmed/tally-agent/internal/updater"
)

const testKey = "k3y-for-tests"

type fakeReleases struct {
	info      updater.Info
	err       error
	installed string
	applied   int
}

func (f *fakeReleases) Latest(context.Context) (updater.Info, error) { return f.info, f.err }
func (f *fakeReleases) CheckAndApply(context.Context) (string, error) {
	f.applied++
	return f.installed, f.err
}

type env struct {
	handler  http.Handler
	store    *config.Store
	tracker  *status.Tracker
	releases *fakeReleases
	restarts chan struct{}
	stops    int
}

func newEnv(t *testing.T) *env {
	t.Helper()
	store := config.NewStore(filepath.Join(t.TempDir(), "agent.json"), config.Config{}, nil)
	cfg := store.Get()
	cfg.ERPURL, cfg.AgentToken = "https://erp.example.com", "super-secret-token"
	if err := store.Update(cfg); err != nil {
		t.Fatal(err)
	}
	e := &env{store: store, tracker: status.New("v1.0.0"), releases: &fakeReleases{}, restarts: make(chan struct{}, 4)}
	client := tally.NewClient(0, func(string, ...any) {})
	client.Sleep = func(context.Context, time.Duration) {}
	e.handler = New(Deps{Store: store, Status: e.tracker, Log: status.NewLogBook(10), Tally: client, Releases: e.releases, Key: testKey, Port: 47615,
		Restart: func() { e.restarts <- struct{}{} }, RestartDelay: time.Millisecond, StopSync: func() bool { e.stops++; return true }})
	return e
}

func (e *env) do(method, path, body string, opts ...func(*http.Request)) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host = "127.0.0.1:47615"
	req.AddCookie(&http.Cookie{Name: cookieName, Value: testKey})
	if method != http.MethodGet {
		req.Header.Set(guardHdr, "1")
	}
	for _, opt := range opts {
		opt(req)
	}
	rec := httptest.NewRecorder()
	e.handler.ServeHTTP(rec, req)
	return rec
}

func TestPageNeedsTheKey(t *testing.T) {
	e := newEnv(t)
	noCookie := func(r *http.Request) { r.Header.Del("Cookie") }
	if rec := e.do("GET", "/", "", noCookie); rec.Code != http.StatusUnauthorized {
		t.Fatalf("no key: %d", rec.Code)
	}
	if rec := e.do("GET", "/?key=wrong", "", noCookie); rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong key: %d", rec.Code)
	}
	rec := e.do("GET", "/?key="+testKey, "", noCookie)
	if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Set-Cookie"), "HttpOnly") || rec.Header().Get("Location") != "/" {
		t.Fatalf("the key must become a cookie and the address must be cleaned: %d %v", rec.Code, rec.Header())
	}
	if rec := e.do("GET", "/", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Tally Agent") {
		t.Fatalf("with the cookie the page opens: %d", rec.Code)
	}
}

func TestOnlyThisComputersAddressIsServed(t *testing.T) {
	e := newEnv(t)
	other := func(r *http.Request) { r.Host = "evil.example.com:47615" }
	if rec := e.do("GET", "/api/status", "", other); rec.Code != http.StatusForbidden {
		t.Fatalf("a foreign host name must be refused (DNS rebinding): %d", rec.Code)
	}
	if rec := e.do("GET", "/healthz", ""); rec.Code != http.StatusOK {
		t.Fatalf("healthz: %d", rec.Code)
	}
}

func TestChangesNeedTheHeader(t *testing.T) {
	e := newEnv(t)
	noHeader := func(r *http.Request) { r.Header.Del(guardHdr) }
	if rec := e.do("PUT", "/api/settings", `{"pollSeconds":9}`, noHeader); rec.Code != http.StatusForbidden {
		t.Fatalf("a change without the header must be refused: %d", rec.Code)
	}
}

func TestStatusNeverContainsTheSecret(t *testing.T) {
	e := newEnv(t)
	rec := e.do("GET", "/api/status", "")
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "super-secret-token") {
		t.Fatalf("the secret must not leave the agent: %d %s", rec.Code, rec.Body.String())
	}
	var got struct {
		Settings struct {
			TokenSet bool   `json:"tokenSet"`
			ERPURL   string `json:"erpUrl"`
		} `json:"settings"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || !got.Settings.TokenSet || got.Settings.ERPURL != "https://erp.example.com" {
		t.Fatalf("unexpected %s", rec.Body.String())
	}
}

func TestSettingsPartialChangeKeepsTheSecret(t *testing.T) {
	e := newEnv(t)
	rec := e.do("PUT", "/api/settings", `{"booksFrom":"2024-03-01","pollSeconds":9,"agentToken":"  "}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	cfg := e.store.Get()
	if cfg.BooksFrom != "2024-03-01" || cfg.PollSeconds != 9 || cfg.AgentToken != "super-secret-token" {
		t.Fatalf("unexpected %+v", cfg)
	}
	if rec := e.do("PUT", "/api/settings", `{"agentToken":"new-secret"}`); rec.Code != http.StatusOK || e.store.Get().AgentToken != "new-secret" {
		t.Fatal("a new secret must replace the old")
	}
	if rec := e.do("PUT", "/api/settings", `{"booksFrom":"soon"}`); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "books_from") {
		t.Fatalf("a bad date must be refused with the reason: %d %s", rec.Code, rec.Body.String())
	}
}

func TestUpdateCheckReportsAndRemembers(t *testing.T) {
	e := newEnv(t)
	e.releases.info = updater.Info{Tag: "v1.1.0", Newer: true, Notes: "fixes"}
	rec := e.do("POST", "/api/update/check", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"newer":true`) {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	if u := e.tracker.Snapshot().Update; u.Latest != "v1.1.0" || !u.Newer {
		t.Fatalf("the window must remember it: %+v", u)
	}
	e.releases.err = errors.New("GitHub answered 403")
	if rec := e.do("POST", "/api/update/check", ""); !strings.Contains(rec.Body.String(), `"ok":false`) || !strings.Contains(rec.Body.String(), "403") {
		t.Fatalf("a failed check must say why: %s", rec.Body.String())
	}
}

func TestUpdateApplyRestartsAfterInstalling(t *testing.T) {
	e := newEnv(t)
	e.releases.installed = "v1.1.0"
	rec := e.do("POST", "/api/update/apply", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"restarting":true`) {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	select {
	case <-e.restarts:
	case <-time.After(2 * time.Second):
		t.Fatal("the agent must restart after installing")
	}
}

func TestNothingToInstallDoesNotRestart(t *testing.T) {
	e := newEnv(t)
	if rec := e.do("POST", "/api/update/apply", ""); !strings.Contains(rec.Body.String(), `"installed":""`) {
		t.Fatalf("%s", rec.Body.String())
	}
	select {
	case <-e.restarts:
		t.Fatal("no restart when nothing was installed")
	case <-time.After(50 * time.Millisecond):
	}
}

func TestBusyAgentRefusesUpdateRestartAndTallyTest(t *testing.T) {
	e := newEnv(t)
	e.tracker.SyncStart("run-1", "127.0.0.1:9000")
	for path, body := range map[string]string{"/api/update/apply": "", "/api/restart": "{}", "/api/tally/test": "{}"} {
		if rec := e.do("POST", path, body); rec.Code != http.StatusConflict {
			t.Errorf("%s while syncing: %d", path, rec.Code)
		}
	}
	if e.releases.applied != 0 {
		t.Fatal("must not touch the program during a Sync")
	}
	if rec := e.do("POST", "/api/restart", `{"force":true}`); rec.Code != http.StatusOK {
		t.Fatalf("force restart: %d", rec.Code)
	}
}

func TestTallyTestRejectsOddAddresses(t *testing.T) {
	e := newEnv(t)
	if rec := e.do("POST", "/api/tally/test", `{"address":"http://evil/x"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("%d", rec.Code)
	}
}

func TestTallyTestReadsMasters(t *testing.T) {
	tallyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`<ENVELOPE><GROUP NAME="G"><PARENT>Primary</PARENT></GROUP><LEDGER NAME="Cash"><PARENT>G</PARENT></LEDGER></ENVELOPE>`))
	}))
	defer tallyServer.Close()
	e := newEnv(t)
	rec := e.do("POST", "/api/tally/test", `{"address":"`+strings.TrimPrefix(tallyServer.URL, "http://")+`"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok":true`) || !strings.Contains(rec.Body.String(), "1 groups, 1 ledgers") {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
}

func TestStopSyncOnlyWhileSyncing(t *testing.T) {
	e := newEnv(t)
	if rec := e.do("POST", "/api/sync/stop", "{}"); rec.Code != http.StatusConflict || e.stops != 0 {
		t.Fatalf("nothing to stop: %d", rec.Code)
	}
	e.tracker.SyncStart("run-1", "127.0.0.1:9000")
	if rec := e.do("POST", "/api/sync/stop", "{}"); rec.Code != http.StatusOK || e.stops != 1 {
		t.Fatalf("stop: %d stops=%d", rec.Code, e.stops)
	}
}

func TestLogoIsServedWithoutTheKey(t *testing.T) {
	e := newEnv(t)
	noCookie := func(r *http.Request) { r.Header.Del("Cookie") }
	rec := e.do("GET", "/icon.png", "", noCookie)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/png" || rec.Body.Len() < 500 {
		t.Fatalf("the window's icon must load before the key is checked: %d %s", rec.Code, rec.Header().Get("Content-Type"))
	}
}
