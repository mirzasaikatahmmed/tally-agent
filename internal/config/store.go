package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
)

// Store holds the live settings. The agent reads them on every round, so a change saved from the app applies without a restart.
type Store struct {
	path     string
	restrict func(path string) error
	mu       sync.RWMutex
	cfg      Config
}

// NewStore makes a Store. restrict (may be nil) limits who can read a newly created settings file, which holds the agent secret.
func NewStore(path string, cfg Config, restrict func(string) error) *Store {
	return &Store{path: path, cfg: cfg, restrict: restrict}
}

// Get returns a copy of the current settings.
func (s *Store) Get() Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg
}

// Update validates next, saves it to the settings file and makes it the live settings.
func (s *Store) Update(next Config) error {
	checked, err := next.withDefaults()
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := save(s.path, checked, s.restrict); err != nil {
		return err
	}
	s.cfg = checked
	return nil
}

func save(path string, cfg Config, restrict func(string) error) error {
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	_, statErr := os.Stat(path)
	// Writing over the existing file keeps its permissions; only a new file needs them set.
	if err := os.WriteFile(path, append(raw, '\n'), 0o600); err != nil {
		return fmt.Errorf("cannot save %s: %w", path, err)
	}
	if errors.Is(statErr, os.ErrNotExist) && restrict != nil {
		if err := restrict(path); err != nil {
			return fmt.Errorf("saved %s but could not restrict who can read it: %w", path, err)
		}
	}
	return nil
}
