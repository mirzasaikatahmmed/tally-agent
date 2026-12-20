// Package config reads the agent's settings from agent.json (next to the program) and environment variables.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// DefaultUpdateRepo is the GitHub repository whose releases the agent updates itself from.
const DefaultUpdateRepo = "mirzasaikatahmmed/tally-agent"

// Config holds everything the agent needs to run.
type Config struct {
	ERPURL       string `json:"erp_url"`
	AgentToken   string `json:"agent_token"`
	BooksFrom    string `json:"books_from"`
	PollSeconds  int    `json:"poll_seconds"`
	TallyPauseMS int    `json:"tally_pause_ms"`
	AutoUpdate   *bool  `json:"auto_update"`
	UpdateRepo   string `json:"update_repo"`
	UIPort       int    `json:"ui_port"`
}

// DefaultUIPort is where the agent's window talks to the background agent (this computer only).
const DefaultUIPort = 47615

var (
	datePattern = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	repoPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
)

// Load reads path (a missing file is fine), lets environment variables override it, fills defaults and validates.
func Load(path string, getenv func(string) string) (Config, error) {
	var cfg Config
	raw, err := os.ReadFile(path)
	switch {
	case err == nil:
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&cfg); err != nil {
			return Config{}, fmt.Errorf("%s is not valid: %w", path, err)
		}
	case !errors.Is(err, os.ErrNotExist):
		return Config{}, fmt.Errorf("cannot read %s: %w", path, err)
	}
	if err := applyEnv(&cfg, getenv); err != nil {
		return Config{}, err
	}
	return cfg.withDefaults()
}

func applyEnv(cfg *Config, getenv func(string) string) error {
	if v := getenv("ERP_URL"); v != "" {
		cfg.ERPURL = v
	}
	if v := getenv("AGENT_TOKEN"); v != "" {
		cfg.AgentToken = v
	}
	if v := getenv("BOOKS_FROM"); v != "" {
		cfg.BooksFrom = v
	}
	if v := getenv("UPDATE_REPO"); v != "" {
		cfg.UpdateRepo = v
	}
	if v := getenv("POLL_SECONDS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return fmt.Errorf("POLL_SECONDS must be a number, got %q", v)
		}
		cfg.PollSeconds = n
	}
	if v := getenv("TALLY_PAUSE_MS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return fmt.Errorf("TALLY_PAUSE_MS must be a number, got %q", v)
		}
		cfg.TallyPauseMS = n
	}
	if v := getenv("AUTO_UPDATE"); v != "" {
		on, err := strconv.ParseBool(v)
		if err != nil {
			return fmt.Errorf("AUTO_UPDATE must be true or false, got %q", v)
		}
		cfg.AutoUpdate = &on
	}
	return nil
}

func (c Config) withDefaults() (Config, error) {
	c.ERPURL = strings.TrimRight(strings.TrimSpace(c.ERPURL), "/")
	c.AgentToken = strings.TrimSpace(c.AgentToken)
	if c.ERPURL != "" && !strings.HasPrefix(c.ERPURL, "https://") && !strings.HasPrefix(c.ERPURL, "http://") {
		return Config{}, fmt.Errorf("erp_url must start with https:// (got %q)", c.ERPURL)
	}
	if c.BooksFrom != "" && !datePattern.MatchString(c.BooksFrom) {
		return Config{}, fmt.Errorf("books_from must look like 2024-03-01 (got %q)", c.BooksFrom)
	}
	if c.PollSeconds == 0 {
		c.PollSeconds = 5
	}
	if c.PollSeconds < 2 {
		c.PollSeconds = 2
	}
	if c.TallyPauseMS == 0 {
		c.TallyPauseMS = 400
	}
	if c.TallyPauseMS < 0 {
		return Config{}, errors.New("tally_pause_ms cannot be negative")
	}
	if c.UpdateRepo == "" {
		c.UpdateRepo = DefaultUpdateRepo
	}
	if !repoPattern.MatchString(c.UpdateRepo) {
		return Config{}, fmt.Errorf("update_repo must look like owner/name (got %q)", c.UpdateRepo)
	}
	if c.UIPort == 0 {
		c.UIPort = DefaultUIPort
	}
	if c.UIPort < 1024 || c.UIPort > 65535 {
		return Config{}, fmt.Errorf("ui_port must be between 1024 and 65535 (got %d)", c.UIPort)
	}
	if c.AutoUpdate == nil {
		on := true
		c.AutoUpdate = &on
	}
	return c, nil
}

// Configured reports whether the ERP address and agent secret are both set.
func (c Config) Configured() bool { return c.ERPURL != "" && c.AgentToken != "" }

// RequireERP reports whether the settings needed to talk to the ERP are present.
func (c Config) RequireERP() error {
	if !c.Configured() {
		return errors.New("erp_url and agent_token are not set: open the Tally Agent app and enter them, or fill them in agent.json")
	}
	return nil
}

// Poll is how long the agent waits between asking the ERP for work.
func (c Config) Poll() time.Duration { return time.Duration(c.PollSeconds) * time.Second }

// Pause is how long the agent waits after each request to Tally, which is easily overloaded.
func (c Config) Pause() time.Duration { return time.Duration(c.TallyPauseMS) * time.Millisecond }
