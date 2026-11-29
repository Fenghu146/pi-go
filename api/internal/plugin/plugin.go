// Package plugin does exactly three things for Pi extensions: install from a
// user-supplied source, update, and enable/disable. There is no marketplace
// backend: the user pastes npm:/git:/https sources, and Pi owns the plugin
// model (settings.json "packages", `pi install`, `pi update --extensions`).
package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

type Item struct {
	Source  string `json:"source"`
	Enabled bool   `json:"enabled"`
}

type Result struct {
	OK     bool   `json:"ok"`
	Output string `json:"output,omitempty"`
	Error  string `json:"error,omitempty"`
}

type Manager struct {
	mu           sync.Mutex
	settingsPath string
	statePath    string
	workdir      string
	bin          string
	disabled     map[string]json.RawMessage
}

func Load(settingsPath, statePath, workdir, bin string) *Manager {
	m := &Manager{
		settingsPath: settingsPath, statePath: statePath,
		workdir: workdir, bin: bin,
		disabled: map[string]json.RawMessage{},
	}
	if raw, err := os.ReadFile(statePath); err == nil {
		_ = json.Unmarshal(raw, &m.disabled)
	}
	return m
}

func (m *Manager) binPath() (string, error) {
	if m.bin != "" {
		if _, err := os.Stat(m.bin); err == nil {
			return m.bin, nil
		}
	}
	if p, err := exec.LookPath("pi"); err == nil {
		return p, nil
	}
	return "", errors.New("pi is not installed in the sandbox")
}

// allowedSource keeps installs to package sources instead of CLI flags or
// shell metacharacters. Everything still runs inside the sandbox.
func allowedSource(src string) error {
	if strings.TrimSpace(src) != src || src == "" {
		return errors.New("source must be non-empty without surrounding spaces")
	}
	for _, r := range src {
		if r < 0x20 || r == 0x7f || r == '\\' || r == '\'' || r == '"' || r == ';' || r == '|' || r == '&' || r == '$' || r == '`' {
			return fmt.Errorf("source contains a forbidden character %q", r)
		}
	}
	for _, p := range []string{"npm:", "git:", "https://", "http://", "ssh://", "file:", "./", "../"} {
		if strings.HasPrefix(src, p) {
			return nil
		}
	}
	return errors.New("source must start with npm:, git:, https://, ssh://, file: or ./")
}

type settings struct {
	Packages []map[string]json.RawMessage `json:"packages,omitempty"`
	// Everything else is preserved verbatim on write.
	rest map[string]json.RawMessage
}

func (m *Manager) readSettings() (*settings, error) {
	s := &settings{rest: map[string]json.RawMessage{}}
	raw, err := os.ReadFile(m.settingsPath)
	if err != nil {
		if os.IsNotExist(err) {
			return s, nil
		}
		return nil, err
	}
	var all map[string]json.RawMessage
	if err := json.Unmarshal(raw, &all); err != nil {
		return nil, fmt.Errorf("settings.json: %w", err)
	}
	if pkgs, ok := all["packages"]; ok {
		_ = json.Unmarshal(pkgs, &s.Packages)
	}
	for k, v := range all {
		if k != "packages" {
			s.rest[k] = v
		}
	}
	return s, nil
}

func (m *Manager) writeSettings(s *settings) error {
	all := map[string]json.RawMessage{}
	for k, v := range s.rest {
		all[k] = v
	}
	if len(s.Packages) > 0 {
		raw, err := json.Marshal(s.Packages)
		if err != nil {
			return err
		}
		all["packages"] = raw
	} else {
		delete(all, "packages")
	}
	raw, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(m.settingsPath), 0o750); err != nil {
		return err
	}
	tmp := m.settingsPath + ".pigo.tmp"
	if err := os.WriteFile(tmp, append(raw, '\n'), 0o640); err != nil {
		return err
	}
	return os.Rename(tmp, m.settingsPath)
}

func sourceOf(entry map[string]json.RawMessage) string {
	raw, ok := entry["source"]
	if !ok {
		return ""
	}
	var s string
	_ = json.Unmarshal(raw, &s)
	return s
}

func (m *Manager) List() []Item {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, err := m.readSettings()
	if err != nil {
		return nil
	}
	items := make([]Item, 0, len(s.Packages)+len(m.disabled))
	for _, p := range s.Packages {
		if src := sourceOf(p); src != "" {
			items = append(items, Item{Source: src, Enabled: true})
		}
	}
	for src := range m.disabled {
		items = append(items, Item{Source: src, Enabled: false})
	}
	return items
}

func (m *Manager) Install(source string) Result {
	if err := allowedSource(source); err != nil {
		return Result{Error: err.Error()}
	}
	return m.run("install", source)
}

func (m *Manager) Update(source string) Result {
	if source == "" {
		return m.run("update", "", "--extensions")
	}
	if err := allowedSource(source); err != nil {
		return Result{Error: err.Error()}
	}
	return m.run("update", source)
}

func (m *Manager) SetEnabled(source string, on bool) Result {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, err := m.readSettings()
	if err != nil {
		return Result{Error: err.Error()}
	}
	if on {
		entry, ok := m.disabled[source]
		if !ok {
			return Result{Error: "not disabled: " + source}
		}
		var pkg map[string]json.RawMessage
		if err := json.Unmarshal(entry, &pkg); err != nil {
			return Result{Error: "stored package entry is corrupt: " + err.Error()}
		}
		delete(m.disabled, source)
		s.Packages = append(s.Packages, pkg)
	} else {
		idx := -1
		for i, p := range s.Packages {
			if sourceOf(p) == source {
				idx = i
				break
			}
		}
		if idx < 0 {
			if _, ok := m.disabled[source]; ok {
				return Result{OK: true}
			}
			return Result{Error: "not installed: " + source}
		}
		raw, _ := json.Marshal(s.Packages[idx])
		var entry json.RawMessage = raw
		m.disabled[source] = entry
		s.Packages = append(s.Packages[:idx], s.Packages[idx+1:]...)
	}
	if err := m.writeSettings(s); err != nil {
		return Result{Error: err.Error()}
	}
	if err := m.persistDisabled(); err != nil {
		return Result{Error: err.Error()}
	}
	return Result{OK: true}
}

func (m *Manager) persistDisabled() error {
	raw, err := json.MarshalIndent(m.disabled, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(m.statePath), 0o750); err != nil {
		return err
	}
	return os.WriteFile(m.statePath, raw, 0o640)
}

func (m *Manager) run(action, source string, extra ...string) Result {
	bin, err := m.binPath()
	if err != nil {
		return Result{Error: err.Error()}
	}
	args := []string{action}
	if source != "" {
		args = append(args, source)
	}
	args = append(args, extra...)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = m.workdir
	cmd.Env = append(os.Environ(),
		"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
		"HOME=/root", "LANG=C.UTF-8", "TERM=dumb")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	out, err := cmd.CombinedOutput()
	text := string(out)
	if len(text) > 16<<10 {
		text = text[len(text)-(16<<10):]
	}
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return Result{Output: text, Error: "command timed out"}
		}
		return Result{Output: text, Error: err.Error()}
	}
	return Result{OK: true, Output: text}
}
