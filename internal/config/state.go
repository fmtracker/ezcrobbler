package config

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// Progress is where one import from a Last.fm user to a FmTracker account got to.
type Progress struct {
	// The window being imported, in Unix seconds; From 0 is the beginning. To is frozen when the
	// import starts, so that Last.fm's pages stay put while new plays come in.
	From       int64 `json:"from"`
	To         int64 `json:"to"`
	TotalPages int   `json:"total_pages"`
	// NextPage is the Last.fm page to fetch next; pages go from oldest (TotalPages) to newest (1).
	// 0 means the window is done.
	NextPage int `json:"next_page"`
	// SyncedUntil is the To of the last import that finished.
	SyncedUntil int64 `json:"synced_until,omitempty"`
	UpdatedAt   int64 `json:"updated_at"`
}

// Unfinished reports whether there is an import to resume.
func (p *Progress) Unfinished() bool { return p != nil && p.NextPage > 0 }

// State holds the Progress of every import, by Key.
type State struct {
	mu      sync.Mutex
	path    string
	Imports map[string]*Progress `json:"imports"`
}

// StatePath is $XDG_STATE_HOME/ezcrobbler/state.json.
func StatePath() string { return filepath.Join(dir("XDG_STATE_HOME", ".local/state"), "state.json") }

// Key names an import from a Last.fm user to a FmTracker account.
func Key(lastfmUser, fmTrackerURL, fmTrackerUser string) string {
	return strings.ToLower(lastfmUser) + " → " + strings.ToLower(fmTrackerUser) + "@" + strings.TrimRight(fmTrackerURL, "/")
}

func LoadState(path string) (*State, error) {
	s := &State{path: path, Imports: map[string]*Progress{}}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(data, s); err != nil {
		return s, err
	}
	if s.Imports == nil {
		s.Imports = map[string]*Progress{}
	}
	return s, nil
}

// Get returns a copy of the progress under key, or nil.
func (s *State) Get(key string) *Progress {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.Imports[key]
	if !ok {
		return nil
	}
	cp := *p
	return &cp
}

// Put stores p under key and writes the file.
func (s *State) Put(key string, p Progress) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Imports[key] = &p
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return writeFile(s.path, append(data, '\n'))
}
