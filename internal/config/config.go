// Package config keeps the settings between runs, and where each import got to.
package config

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Ways to sign in to FmTracker.
const (
	AuthToken    = "token"    // an API token from POST /v1/me/tokens
	AuthPassword = "password" // username and password; the session ends after the import
	AuthDevice   = "device"   // OAuth device flow, needs an app's client_id
)

// Config is what the user sets. Secrets are only written when Remember is on.
type Config struct {
	LastfmAPIKey      string `json:"lastfm_api_key,omitempty"`
	LastfmUser        string `json:"lastfm_user,omitempty"`
	FmTrackerURL      string `json:"fmtracker_url,omitempty"`
	FmTrackerAuth     string `json:"fmtracker_auth,omitempty"`
	FmTrackerToken    string `json:"fmtracker_token,omitempty"`
	FmTrackerUsername string `json:"fmtracker_username,omitempty"`
	FmTrackerClientID string `json:"fmtracker_client_id,omitempty"`
	ClientName        string `json:"client_name,omitempty"`
	BatchSize         int    `json:"batch_size,omitempty"`
	Concurrency       int    `json:"concurrency,omitempty"`
	Remember          bool   `json:"remember"`
}

// Defaults are used for whatever the file, environment and flags leave empty.
func Defaults() Config {
	return Config{
		FmTrackerAuth: AuthToken,
		ClientName:    "Last.fm import",
		BatchSize:     1000,
		Concurrency:   4,
		Remember:      true,
	}
}

func dir(env, fallback string) string {
	if d := os.Getenv(env); d != "" {
		return filepath.Join(d, "ezcrobbler")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(os.TempDir(), "ezcrobbler")
	}
	return filepath.Join(home, fallback, "ezcrobbler")
}

// Path is $XDG_CONFIG_HOME/ezcrobbler/config.json.
func Path() string { return filepath.Join(dir("XDG_CONFIG_HOME", ".config"), "config.json") }

// Load reads the file at path over the defaults. A missing file is not an error.
func Load(path string) (Config, error) {
	cfg := Defaults()
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return cfg, err
	}
	err = json.Unmarshal(data, &cfg)
	return cfg, err
}

// ApplyEnv takes the variables the other fmtracker tools use too.
func (c *Config) ApplyEnv() {
	set := func(dst *string, names ...string) {
		for _, name := range names {
			if v := strings.TrimSpace(os.Getenv(name)); v != "" {
				*dst = v
				return
			}
		}
	}
	set(&c.LastfmAPIKey, "LASTFM_API_KEY")
	set(&c.LastfmUser, "LASTFM_USER", "LASTFM_USERNAME")
	set(&c.FmTrackerURL, "FMTRACKER_URL", "FMTRACKER_API_URL")
	set(&c.FmTrackerClientID, "FMTRACKER_CLIENT_ID")
	if v := strings.TrimSpace(os.Getenv("FMTRACKER_TOKEN")); v != "" {
		c.FmTrackerToken = v
		c.FmTrackerAuth = AuthToken
	}
}

// Save writes the settings, readable only by the user. Without Remember the secrets stay out.
func Save(path string, c Config) error {
	if !c.Remember {
		c.LastfmAPIKey, c.FmTrackerToken = "", ""
	}
	if c.FmTrackerAuth == AuthPassword {
		c.FmTrackerToken = "" // a session token, ended after the import
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return writeFile(path, append(data, '\n'))
}

// writeFile replaces path atomically, with mode 0600.
func writeFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
