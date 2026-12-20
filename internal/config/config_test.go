package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func env(values map[string]string) func(string) string {
	return func(k string) string { return values[k] }
}

func write(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "agent.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadFileDefaultsAndEnvOverride(t *testing.T) {
	path := write(t, `{"erp_url":"https://api.example.com/","agent_token":"file-token","books_from":"2024-03-01"}`)
	cfg, err := Load(path, env(map[string]string{"AGENT_TOKEN": "env-token", "POLL_SECONDS": "1"}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ERPURL != "https://api.example.com" || cfg.AgentToken != "env-token" || cfg.PollSeconds != 2 || cfg.TallyPauseMS != 400 || !*cfg.AutoUpdate || cfg.UpdateRepo != DefaultUpdateRepo {
		t.Fatalf("unexpected config %+v", cfg)
	}
}

func TestLoadMissingFileUsesEnvironment(t *testing.T) {
	cfg, err := Load(filepath.Join(t.TempDir(), "none.json"), env(map[string]string{"ERP_URL": "http://localhost:3001", "AGENT_TOKEN": "t", "AUTO_UPDATE": "false"}))
	if err != nil || cfg.RequireERP() != nil || *cfg.AutoUpdate {
		t.Fatalf("cfg=%+v err=%v", cfg, err)
	}
}

func TestLoadRejectsBadSettings(t *testing.T) {
	cases := map[string]string{
		`{"erp_url":"api.example.com"}`: "https://",
		`{"books_from":"01-03-2024"}`:   "books_from",
		`{"update_repo":"not a repo"}`:  "update_repo",
		`{"agent_tokn":"typo"}`:         "unknown field",
		`{"tally_pause_ms":-1}`:         "negative",
		`not json`:                      "not valid",
	}
	for body, want := range cases {
		if _, err := Load(write(t, body), env(nil)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: want error containing %q, got %v", body, want, err)
		}
	}
	if _, err := Load(write(t, `{}`), env(map[string]string{"POLL_SECONDS": "soon"})); err == nil {
		t.Error("a non-numeric POLL_SECONDS should be rejected")
	}
}

func TestRequireERP(t *testing.T) {
	cfg, _ := Load(filepath.Join(t.TempDir(), "none.json"), env(nil))
	if cfg.RequireERP() == nil {
		t.Fatal("missing url and token should be reported")
	}
}
