package daemon

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	// DefaultPort is the loopback port nod listens on when config.json says nothing else.
	DefaultPort = 8790

	stateFileName  = "state.json"
	configFileName = "config.json"
	socketFileName = "nod.sock"

	dirMode  = 0o700
	fileMode = 0o600
)

// State is what is persisted in state.json. Only the SHA-256 hash of the
// device token is ever written; the raw token exists only in the phone's cookie.
type State struct {
	TokenHash   string `json:"tokenHash,omitempty"`
	DeviceLabel string `json:"deviceLabel,omitempty"`
	PairedAt    string `json:"pairedAt,omitempty"`
}

// Config is what is persisted in config.json.
type Config struct {
	Port      int    `json:"port"`
	PublicURL string `json:"public_url,omitempty"`
}

// Store owns the state folder (~/.agent-phone by default): state.json and
// config.json, both mode 0600 inside a mode 0700 folder.
type Store struct {
	dir    string
	mu     sync.Mutex
	state  State
	config Config
}

// DefaultDir returns ~/.agent-phone.
func DefaultDir() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ".agent-phone"
	}
	return filepath.Join(home, ".agent-phone")
}

// OpenStore opens or creates the state folder and loads state.json and
// config.json, creating config.json with the default port when missing.
func OpenStore(dir string) (*Store, error) {
	if dir == "" {
		dir = DefaultDir()
	}
	if err := os.MkdirAll(dir, dirMode); err != nil {
		return nil, fmt.Errorf("create state folder: %w", err)
	}
	if err := os.Chmod(dir, dirMode); err != nil {
		return nil, fmt.Errorf("protect state folder: %w", err)
	}
	s := &Store{dir: dir, config: Config{Port: DefaultPort}}

	statePath := s.StatePath()
	if err := readJSON(statePath, &s.state); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("read %s: %w", stateFileName, err)
		}
	} else {
		_ = os.Chmod(statePath, fileMode)
	}

	cfgPath := s.ConfigPath()
	cfgExists := true
	if err := readJSON(cfgPath, &s.config); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("read %s: %w", configFileName, err)
		}
		cfgExists = false
	} else {
		_ = os.Chmod(cfgPath, fileMode)
	}
	if s.config.Port <= 0 {
		s.config.Port = DefaultPort
	}
	if !cfgExists {
		s.mu.Lock()
		err := s.writeFileLocked(configFileName, s.config)
		s.mu.Unlock()
		if err != nil {
			return nil, fmt.Errorf("write %s: %w", configFileName, err)
		}
	}
	return s, nil
}

func readJSON(path string, v any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	return json.Unmarshal(data, v)
}

// writeFileLocked writes v as JSON to <dir>/<name> atomically with mode 0600.
func (s *Store) writeFileLocked(name string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(s.dir, name+".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(fileMode); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, filepath.Join(s.dir, name))
}

// Dir returns the state folder.
func (s *Store) Dir() string { return s.dir }

// SocketPath returns <dir>/nod.sock.
func (s *Store) SocketPath() string { return filepath.Join(s.dir, socketFileName) }

// StatePath returns <dir>/state.json.
func (s *Store) StatePath() string { return filepath.Join(s.dir, stateFileName) }

// ConfigPath returns <dir>/config.json.
func (s *Store) ConfigPath() string { return filepath.Join(s.dir, configFileName) }

// Port returns the configured loopback port (default 8790).
func (s *Store) Port() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.config.Port <= 0 {
		return DefaultPort
	}
	return s.config.Port
}

// SetPort stores a new loopback port in config.json.
func (s *Store) SetPort(port int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if port <= 0 {
		port = DefaultPort
	}
	if s.config.Port == port {
		return nil
	}
	prev := s.config.Port
	s.config.Port = port
	if err := s.writeFileLocked(configFileName, s.config); err != nil {
		s.config.Port = prev
		return err
	}
	return nil
}

// PublicURL returns the public https address stored in config.json, if any.
func (s *Store) PublicURL() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.config.PublicURL
}

// SetPublicURL stores the public address (for example the Tailscale Funnel URL).
func (s *Store) SetPublicURL(url string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.config.PublicURL == url {
		return nil
	}
	prev := s.config.PublicURL
	s.config.PublicURL = url
	if err := s.writeFileLocked(configFileName, s.config); err != nil {
		s.config.PublicURL = prev
		return err
	}
	return nil
}

// Paired reports whether a phone token hash is on record.
func (s *Store) Paired() bool {
	return s.StateCopy().TokenHash != ""
}

// StateCopy returns a copy of the stored state.
func (s *Store) StateCopy() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state
}

// SetPair stores the hash of a newly paired phone's token. The raw token is
// never stored.
func (s *Store) SetPair(tokenHash, label string, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	prev := s.state
	s.state = State{
		TokenHash:   tokenHash,
		DeviceLabel: label,
		PairedAt:    at.UTC().Format(time.RFC3339),
	}
	if err := s.writeFileLocked(stateFileName, s.state); err != nil {
		s.state = prev
		return err
	}
	return nil
}

// ClearPair forgets the paired phone by removing the stored token hash.
func (s *Store) ClearPair() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state == (State{}) {
		return nil
	}
	prev := s.state
	s.state = State{}
	if err := s.writeFileLocked(stateFileName, s.state); err != nil {
		s.state = prev
		return err
	}
	return nil
}
