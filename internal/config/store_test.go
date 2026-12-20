package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestStoreUpdateSavesAndAppliesLive(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent.json")
	restricted := 0
	store := NewStore(path, Config{}, func(string) error { restricted++; return nil })
	next := store.Get()
	next.ERPURL, next.AgentToken, next.BooksFrom = "https://erp.example.com/", "secret", "2024-03-01"
	if err := store.Update(next); err != nil {
		t.Fatal(err)
	}
	got := store.Get()
	if got.ERPURL != "https://erp.example.com" || got.PollSeconds != 5 || got.UIPort != DefaultUIPort || restricted != 1 {
		t.Fatalf("unexpected %+v restricted=%d", got, restricted)
	}
	reloaded, err := Load(path, func(string) string { return "" })
	if err != nil || reloaded.AgentToken != "secret" || reloaded.BooksFrom != "2024-03-01" {
		t.Fatalf("saved file does not read back: %+v %v", reloaded, err)
	}
	if err := store.Update(got); err != nil || restricted != 1 {
		t.Fatalf("an existing file keeps its permissions (restricted=%d, err=%v)", restricted, err)
	}
}

func TestStoreRejectsBadSettingsAndKeepsOldOnes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent.json")
	store := NewStore(path, Config{}, nil)
	bad := store.Get()
	bad.BooksFrom = "yesterday"
	if err := store.Update(bad); err == nil {
		t.Fatal("a bad date must be refused")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("nothing may be written for a refused change")
	}
	if store.Get().BooksFrom != "" {
		t.Fatal("the live settings must not change")
	}
}

func TestUIPortRange(t *testing.T) {
	if _, err := (Config{UIPort: 80}).withDefaults(); err == nil {
		t.Fatal("a privileged port must be refused")
	}
}
