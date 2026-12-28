// Package trust persists the allow-list of paired devices, keyed by the
// SHA-256 fingerprint of each peer's Ed25519 public key.
package trust

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"laninput/internal/identity"
)

const storeVersion = 1

// Peer is one trusted remote device.
type Peer struct {
	Fingerprint string    `json:"fingerprint"`
	DeviceID    string    `json:"deviceId"`
	Name        string    `json:"name"`
	Role        string    `json:"role,omitempty"`
	Endpoint    string    `json:"endpoint,omitempty"` // host:port for receivers; empty for senders
	PairedAt    time.Time `json:"pairedAt"`
	LastSeen    time.Time `json:"lastSeen,omitempty"`
}

type storedStore struct {
	Version int    `json:"version"`
	Peers   []Peer `json:"peers"`
}

// Store is a concurrency-safe allow-list backed by a JSON file.
type Store struct {
	mu    sync.RWMutex
	path  string
	peers map[string]Peer
}

// Load reads a store from path. A missing file is an empty store; a corrupt
// file is an error (the caller should not silently discard trust decisions).
func Load(path string) (*Store, error) {
	s := &Store{path: path, peers: map[string]Peer{}}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return s, nil
		}
		return nil, err
	}
	var st storedStore
	if err := json.Unmarshal(data, &st); err != nil {
		return nil, fmt.Errorf("trust: parse %s: %w", path, err)
	}
	for _, p := range st.Peers {
		fp, err := identity.NormalizeFingerprint(p.Fingerprint)
		if err != nil {
			return nil, fmt.Errorf("trust: %w", err)
		}
		p.Fingerprint = fp
		if p.DeviceID == "" {
			p.DeviceID = fp[:16]
		}
		s.peers[fp] = p
	}
	return s, nil
}

func (s *Store) saveLocked() error {
	list := make([]Peer, 0, len(s.peers))
	for _, p := range s.peers {
		list = append(list, p)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].PairedAt.Before(list[j].PairedAt) })
	data, err := json.MarshalIndent(storedStore{Version: storeVersion, Peers: list}, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(s.path), ".peers-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, s.path)
}

// Add inserts or replaces a trusted peer and persists the store.
func (s *Store) Add(p Peer) error {
	fp, err := identity.NormalizeFingerprint(p.Fingerprint)
	if err != nil {
		return err
	}
	p.Fingerprint = fp
	if p.DeviceID == "" {
		p.DeviceID = fp[:16]
	}
	p.Name = strings.TrimSpace(p.Name)
	if p.PairedAt.IsZero() {
		p.PairedAt = time.Now().UTC()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.peers[fp] = p
	return s.saveLocked()
}

// Remove deletes a peer. It reports whether the peer existed.
func (s *Store) Remove(fingerprint string) (bool, error) {
	fp, err := identity.NormalizeFingerprint(fingerprint)
	if err != nil {
		return false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.peers[fp]; !ok {
		return false, nil
	}
	delete(s.peers, fp)
	return true, s.saveLocked()
}

// IsTrusted reports whether fingerprint is in the allow-list.
func (s *Store) IsTrusted(fingerprint string) bool {
	fp, err := identity.NormalizeFingerprint(fingerprint)
	if err != nil {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, ok := s.peers[fp]
	return ok
}

// Get returns a trusted peer by fingerprint.
func (s *Store) Get(fingerprint string) (Peer, bool) {
	fp, err := identity.NormalizeFingerprint(fingerprint)
	if err != nil {
		return Peer{}, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	p, ok := s.peers[fp]
	return p, ok
}

// List returns trusted peers in pairing order.
func (s *Store) List() []Peer {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Peer, 0, len(s.peers))
	for _, p := range s.peers {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].PairedAt.Before(out[j].PairedAt) })
	return out
}

// Touch updates the display name, endpoint and last-seen time without changing
// the pairing time. Persistence errors are returned but callers may ignore them.
func (s *Store) Touch(fingerprint, name, endpoint string, seen time.Time) error {
	fp, err := identity.NormalizeFingerprint(fingerprint)
	if err != nil {
		return err
	}
	if seen.IsZero() {
		seen = time.Now().UTC()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.peers[fp]
	if !ok {
		return fmt.Errorf("trust: peer %s is not trusted", fp[:12])
	}
	changed := false
	if name != "" && p.Name != name {
		p.Name = name
		changed = true
	}
	if endpoint != "" && p.Endpoint != endpoint {
		p.Endpoint = endpoint
		changed = true
	}
	p.LastSeen = seen.UTC()
	s.peers[fp] = p
	if changed {
		return s.saveLocked()
	}
	return nil
}
