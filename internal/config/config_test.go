package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSaveKeepsSecretsOnlyWhenRemembered(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "config.json")
	c := Defaults()
	c.LastfmAPIKey, c.FmTrackerToken, c.LastfmUser = "key", "tok", "rj"

	c.Remember = false
	if err := Save(path, c); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.LastfmAPIKey != "" || got.FmTrackerToken != "" || got.LastfmUser != "rj" {
		t.Fatalf("saved %+v", got)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v", info.Mode())
	}

	c.Remember = true
	Save(path, c)
	if got, _ = Load(path); got.LastfmAPIKey != "key" || got.FmTrackerToken != "tok" {
		t.Fatalf("saved %+v", got)
	}

	c.FmTrackerAuth = AuthPassword // a session token is never kept
	Save(path, c)
	if got, _ = Load(path); got.FmTrackerToken != "" {
		t.Fatalf("saved %+v", got)
	}
}

func TestStateRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	s, _ := LoadState(path)
	key := Key("RJ", "https://fm.example/", "alice")
	if err := s.Put(key, Progress{To: 10, TotalPages: 5, NextPage: 3}); err != nil {
		t.Fatal(err)
	}
	s, err := LoadState(path)
	if err != nil {
		t.Fatal(err)
	}
	if p := s.Get(Key("rj", "https://fm.example", "Alice")); !p.Unfinished() || p.NextPage != 3 {
		t.Fatalf("progress = %+v", p)
	}
}
