// Package state persists the handful of facts that must survive a control
// plane restart: boot timings, the discovered amp version, and the layers the
// host has finished extracting.
package state

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type Data struct {
	BootedAt      string `json:"booted_at,omitempty"`
	ColdStartMs   int64  `json:"sshd_ready_ms,omitempty"`
	ControlUpMs   int64  `json:"control_up_ms,omitempty"`
	AmpVersion    string `json:"amp_version,omitempty"`
	AmpCheckedAt  string `json:"amp_checked_at,omitempty"`
	RootfsVersion string `json:"rootfs_version,omitempty"`
}

type Store struct {
	mu   sync.Mutex
	path string
	Data Data
}

func Open(dir string) *Store {
	s := &Store{path: filepath.Join(dir, "state.json")}
	raw, err := os.ReadFile(s.path)
	if err == nil {
		_ = json.Unmarshal(raw, &s.Data)
	}
	return s
}

func (s *Store) Snapshot() Data {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Data
}

func (s *Store) Update(fn func(*Data)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn(&s.Data)
	_ = os.MkdirAll(filepath.Dir(s.path), 0o750)
	tmp := s.path + ".tmp"
	raw, err := json.MarshalIndent(s.Data, "", "  ")
	if err != nil {
		return
	}
	if err := os.WriteFile(tmp, raw, 0o640); err == nil {
		_ = os.Rename(tmp, s.path)
	}
}

// Layers mirrors opt/pigo/state/layers.json, written by the Android host as it
// unpacks the rootfs. The control plane reads it to gate units that need an
// optional layer (see manifest requires_layers).
type Layers struct {
	Candidates []string

	mu      sync.Mutex
	mtime   time.Time
	current map[string]string
}

func NewLayers(paths ...string) *Layers {
	return &Layers{Candidates: paths, current: map[string]string{}}
}

func (l *Layers) Get() map[string]string {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.refreshLocked()
	out := make(map[string]string, len(l.current))
	for k, v := range l.current {
		out[k] = v
	}
	return out
}

func (l *Layers) Ready(names ...string) bool {
	if len(names) == 0 {
		return true
	}
	snapshot := l.Get()
	for _, n := range names {
		if snapshot[n] != "ready" {
			return false
		}
	}
	return true
}

func (l *Layers) refreshLocked() {
	for _, p := range l.Candidates {
		fi, err := os.Stat(p)
		if err != nil {
			continue
		}
		if !fi.ModTime().After(l.mtime) {
			return
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return
		}
		var m map[string]string
		if err := json.Unmarshal(raw, &m); err != nil {
			return
		}
		l.current = m
		l.mtime = fi.ModTime()
		return
	}
}
