// Package agent describes and supervises the processes that run inside the
// sandbox. There is no systemd here: proot cannot start it. A tiny supervisor
// (this package) plus tini as PID 1 covers restart, backoff and accounting.
package agent

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/pi-go/pi-go/api/internal/adapter"
)

// Manifest is the on-disk contract for one unit: agents.d/<name>/manifest.json.
type Manifest struct {
	Bin         string            `json:"bin"`
	Args        []string          `json:"args"`
	Env         map[string]string `json:"env"`
	Workdir     string            `json:"workdir"`
	Autostart   bool              `json:"autostart"`
	Restart     string            `json:"restart"` // always | on-failure | never
	Health      Health            `json:"health"`
	Policy      string            `json:"policy"` // always | on-demand
	IdleTimeout int               `json:"idle_timeout_sec"`
	MinMemMB    int               `json:"min_mem_mb"`
	MaxRestarts int               `json:"max_restarts"` // 0 = unlimited
	Description string            `json:"description"`
	Requires    []string          `json:"requires_layers"` // e.g. ["extra"]

	// Chat describes how the agent participates in chat sessions. Empty bin
	// falls back to Bin; adapter "auto" probes the binary at session creation.
	Chat adapter.Spec `json:"chat"`
}

type Health struct {
	Type    string `json:"type"` // none | cmd | tcp | http
	Target  string `json:"target"`
	Timeout int    `json:"timeout_sec"`
}

// allowedBinRoots keeps a manifest from pointing at something outside the
// sandbox toolset. /workspace is intentionally excluded: users must not be
// able to turn a writable directory into an autostart payload.
var allowedBinRoots = []string{"/usr", "/bin", "/sbin", "/opt/pigo"}

func (m *Manifest) applyDefaults(name string) error {
	if m.Bin == "" {
		return fmt.Errorf("manifest %s: bin is required", name)
	}
	if !strings.HasPrefix(m.Bin, "/") {
		return fmt.Errorf("manifest %s: bin must be absolute", name)
	}
	ok := false
	for _, r := range allowedBinRoots {
		if m.Bin == r || strings.HasPrefix(m.Bin, r+"/") {
			ok = true
			break
		}
	}
	if !ok {
		return fmt.Errorf("manifest %s: bin %q outside %s", name, m.Bin, strings.Join(allowedBinRoots, ", "))
	}
	if m.Restart == "" {
		m.Restart = "on-failure"
	}
	switch m.Restart {
	case "always", "on-failure", "never":
	default:
		return fmt.Errorf("manifest %s: bad restart %q", name, m.Restart)
	}
	if m.Policy == "" {
		m.Policy = "on-demand"
	}
	switch m.Policy {
	case "always", "on-demand":
	default:
		return fmt.Errorf("manifest %s: bad policy %q", name, m.Policy)
	}
	if m.IdleTimeout == 0 {
		m.IdleTimeout = 600
	}
	if m.Health.Type == "" {
		m.Health.Type = "none"
	}
	switch m.Health.Type {
	case "none", "cmd", "tcp", "http":
	default:
		return fmt.Errorf("manifest %s: bad health type %q", name, m.Health.Type)
	}
	if m.Health.Type != "none" && m.Health.Target == "" {
		return fmt.Errorf("manifest %s: health target required for %q", name, m.Health.Type)
	}
	if m.Health.Timeout == 0 {
		m.Health.Timeout = 5
	}
	if m.Env == nil {
		m.Env = map[string]string{}
	}
	if m.Chat.Bin == "" {
		m.Chat.Bin = m.Bin
	}
	if m.Chat.Adapter == "" {
		m.Chat.Adapter = "auto"
	}
	switch m.Chat.Adapter {
	case "auto", "rpc", "headless", "pty":
	default:
		return fmt.Errorf("manifest %s: bad chat adapter %q", name, m.Chat.Adapter)
	}
	switch m.Chat.StreamFormat {
	case "", "jsonl", "text":
	default:
		return fmt.Errorf("manifest %s: bad chat stream_format %q", name, m.Chat.StreamFormat)
	}
	return nil
}

type Loaded struct {
	Name     string
	Dir      string
	Manifest *Manifest
	Err      error
}

// Discover reads agents.d/*/manifest.json. A broken manifest is reported, not
// fatal: one bad agent must not take down sshd or the control plane.
func Discover(dir string) []Loaded {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	out := make([]Loaded, 0, len(names))
	for _, name := range names {
		path := filepath.Join(dir, name, "manifest.json")
		raw, err := os.ReadFile(path)
		if err != nil {
			out = append(out, Loaded{Name: name, Dir: filepath.Join(dir, name), Err: err})
			continue
		}
		var m Manifest
		if err := json.Unmarshal(raw, &m); err != nil {
			out = append(out, Loaded{Name: name, Dir: filepath.Join(dir, name), Err: fmt.Errorf("parse: %w", err)})
			continue
		}
		if err := m.applyDefaults(name); err != nil {
			out = append(out, Loaded{Name: name, Dir: filepath.Join(dir, name), Err: err})
			continue
		}
		out = append(out, Loaded{Name: name, Dir: filepath.Join(dir, name), Manifest: &m})
	}
	return out
}

// Backoff maps an attempt count to the restart delay: 1s,2s,4s,8s,16s,30s,30s...
func Backoff(attempts int) time.Duration {
	if attempts < 1 {
		attempts = 1
	}
	d := time.Second << uint(min(attempts-1, 5))
	if d > 30*time.Second {
		d = 30 * time.Second
	}
	return d
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
