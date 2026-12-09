// Package store reads and writes pr-radar's settings and saved results.
package store

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/RR-T/gh-pr-radar/internal/radar"
)

// Notify says which events send a notification.
type Notify struct {
	Review   bool `json:"review"`   // asked to review, or asked again
	Approved bool `json:"approved"` // one of mine approved
	Changes  bool `json:"changes"`  // changes requested on one of mine
	CI       bool `json:"ci"`       // CI started failing on one of mine
}

// Allows reports whether an event kind is switched on.
func (n Notify) Allows(k radar.EventKind) bool {
	switch k {
	case radar.ReviewRequested, radar.AskedAgain:
		return n.Review
	case radar.GotApproved:
		return n.Approved
	case radar.GotChanges:
		return n.Changes
	case radar.CIFailing:
		return n.CI
	}
	return false
}

// Config is the user's settings.
type Config struct {
	// Watched lists repos whose review requests show. Nil means the repo
	// picker hasn't been used yet, so every repo shows.
	Watched []string `json:"watched"`
	// Known lists repos the picker has already shown, so new ones stand out.
	Known          []string `json:"known"`
	ShowDrafts     bool     `json:"showDrafts"`
	Notify         Notify   `json:"notify"`
	RefreshMinutes int      `json:"refreshMinutes"`
}

// Filters returns the parts of the config that decide what shows.
func (c Config) Filters() radar.Filters {
	return radar.Filters{Watched: c.Watched, ShowDrafts: c.ShowDrafts}
}

// Refresh is how often the screen refreshes while open.
func (c Config) Refresh() time.Duration {
	if c.RefreshMinutes <= 0 {
		return 5 * time.Minute
	}
	return time.Duration(c.RefreshMinutes) * time.Minute
}

// State is what the last checks found.
type State struct {
	// Latest is the newest result from any source, shown when the screen opens.
	Latest *radar.Snapshot `json:"latest"`
	// Notified is what the background check last compared against. Only the
	// check writes it, so opening the screen never swallows a notification.
	Notified   *radar.Snapshot `json:"notified"`
	LastViewed time.Time       `json:"lastViewed"`
	LastError  string          `json:"lastError,omitempty"`
}

func home() string {
	h, _ := os.UserHomeDir()
	return h
}

func configPath() string {
	if d := os.Getenv("XDG_CONFIG_HOME"); d != "" {
		return filepath.Join(d, "pr-radar", "config.json")
	}
	return filepath.Join(home(), ".config", "pr-radar", "config.json")
}

func statePath() string {
	if d := os.Getenv("XDG_CACHE_HOME"); d != "" {
		return filepath.Join(d, "pr-radar", "state.json")
	}
	return filepath.Join(home(), ".cache", "pr-radar", "state.json")
}

func load(path string, v interface{}) (bool, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal(b, v)
}

// save writes to a temp file and renames it, so the screen and the background
// check never see a half-written file.
func save(path string, v interface{}) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// LoadConfig returns the settings, or the defaults if there are none yet.
func LoadConfig() (Config, error) {
	c := Config{Notify: Notify{true, true, true, true}, RefreshMinutes: 5, ShowDrafts: true}
	_, err := load(configPath(), &c)
	return c, err
}

// SaveConfig writes the settings.
func SaveConfig(c Config) error { return save(configPath(), c) }

// LoadState returns the saved results, or an empty state.
func LoadState() (State, error) {
	var s State
	_, err := load(statePath(), &s)
	return s, err
}

// UpdateState reads the state, applies a change and writes it back, so two
// writers only touch their own fields.
func UpdateState(change func(*State)) error {
	s, err := LoadState()
	if err != nil {
		s = State{}
	}
	change(&s)
	return save(statePath(), s)
}
