package config

import (
	"errors"
	"strings"
	"sync"
)

// Clone returns a deep copy.
func (c Config) Clone() Config {
	out := c
	out.Cues.Thresholds = append([]Threshold(nil), c.Cues.Thresholds...)
	out.Cues.Types = append([]string(nil), c.Cues.Types...)
	out.Display.Colors = make(map[string]ColorPair, len(c.Display.Colors))
	for k, v := range c.Display.Colors {
		out.Display.Colors[k] = v
	}
	out.Light.Levels = make(map[string]LightLevel, len(c.Light.Levels))
	for k, v := range c.Light.Levels {
		out.Light.Levels[k] = v
	}
	return out
}

// Store holds the live configuration. Safe for concurrent use.
type Store struct {
	mu   sync.RWMutex
	cfg  Config
	save func(Config) error
	subs []func(Config)
}

// NewStore returns a store seeded with cfg; save persists changes (may be nil).
func NewStore(cfg Config, save func(Config) error) *Store {
	cfg.Normalize()
	if save == nil {
		save = func(Config) error { return nil }
	}
	return &Store{cfg: cfg, save: save}
}

// Get returns a deep copy of the current configuration.
func (s *Store) Get() Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg.Clone()
}

// ValidationError lists problems with a proposed configuration.
type ValidationError struct{ Problems []string }

func (e *ValidationError) Error() string { return strings.Join(e.Problems, "; ") }

// Update applies fn to a copy, validates, persists and publishes it.
func (s *Store) Update(fn func(*Config)) (Config, error) {
	s.mu.Lock()
	next := s.cfg.Clone()
	fn(&next)
	next.Normalize()
	if p := next.Validate(); len(p) > 0 {
		s.mu.Unlock()
		return Config{}, &ValidationError{Problems: p}
	}
	if err := s.save(next); err != nil {
		s.mu.Unlock()
		return Config{}, err
	}
	s.cfg = next
	subs := append([]func(Config){}, s.subs...)
	s.mu.Unlock()
	for _, f := range subs {
		f(next.Clone())
	}
	return next.Clone(), nil
}

// Subscribe registers a change listener.
func (s *Store) Subscribe(fn func(Config)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.subs = append(s.subs, fn)
}

// Secret names.
const (
	SecretGeminiKey = "gemini_api_key"
)

// Secrets is persisted separately with 0600 permissions and never returned by the API.
type Secrets struct {
	GeminiAPIKey string `json:"gemini_api_key,omitempty"`
}

// SecretStore holds provider credentials. Values are write-only through the API.
type SecretStore struct {
	mu       sync.RWMutex
	s        Secrets
	fallback map[string]string // e.g. environment variables in development
	save     func(Secrets) error
}

// NewSecretStore returns a secret store; fallback values are used when no
// persisted value exists and are never persisted.
func NewSecretStore(s Secrets, fallback map[string]string, save func(Secrets) error) *SecretStore {
	if save == nil {
		save = func(Secrets) error { return nil }
	}
	return &SecretStore{s: s, fallback: fallback, save: save}
}

// ErrUnknownSecret is returned for unsupported secret names.
var ErrUnknownSecret = errors.New("unknown secret name")

// Get returns the secret value ("" if unset).
func (st *SecretStore) Get(name string) string {
	st.mu.RLock()
	defer st.mu.RUnlock()
	v := ""
	if name == SecretGeminiKey {
		v = st.s.GeminiAPIKey
	}
	if v == "" {
		v = st.fallback[name]
	}
	return v
}

// Configured reports which secrets are present, and where from.
func (st *SecretStore) Configured() map[string]string {
	st.mu.RLock()
	defer st.mu.RUnlock()
	out := map[string]string{SecretGeminiKey: "missing"}
	if st.s.GeminiAPIKey != "" {
		out[SecretGeminiKey] = "stored"
	} else if st.fallback[SecretGeminiKey] != "" {
		out[SecretGeminiKey] = "environment"
	}
	return out
}

// Set stores (or with value "" clears) a secret.
func (st *SecretStore) Set(name, value string) error {
	value = strings.TrimSpace(value)
	if len(value) > 512 || strings.ContainsAny(value, "\r\n\t ") {
		return errors.New("secret value has invalid length or characters")
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	next := st.s
	switch name {
	case SecretGeminiKey:
		next.GeminiAPIKey = value
	default:
		return ErrUnknownSecret
	}
	if err := st.save(next); err != nil {
		return err
	}
	st.s = next
	return nil
}
