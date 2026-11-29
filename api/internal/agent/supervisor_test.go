package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pi-go/pi-go/api/internal/config"
)

func writeUnit(t *testing.T, root, name, body string) {
	t.Helper()
	dir := filepath.Join(root, "agents", name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func newTestManager(t *testing.T, units map[string]string, extraReady func() bool) *Manager {
	t.Helper()
	root := t.TempDir()
	cfg := config.Config{
		PigoRoot:   root,
		AgentDir:   filepath.Join(root, "agents"),
		Workspace:  t.TempDir(),
		StateDir:   t.TempDir(),
		LogDir:     t.TempDir(),
		Policy:     "on-demand",
		LogCapByte: 1 << 20,
	}
	for name, body := range units {
		writeUnit(t, root, name, body)
	}
	m := NewManager(cfg, extraReady)
	m.IdleTick = 100 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	go m.Run(ctx)
	t.Cleanup(func() {
		cancel()
		m.Stop()
		time.Sleep(50 * time.Millisecond)
	})
	return m
}

func waitFor(t *testing.T, what string, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func stateOf(m *Manager, name string) Snapshot {
	s, _ := m.Get(name)
	return s
}

func TestBackoffLadder(t *testing.T) {
	want := []time.Duration{1, 2, 4, 8, 16, 30, 30, 30}
	for i, secs := range want {
		if got := Backoff(i + 1); got != secs*time.Second {
			t.Fatalf("Backoff(%d) = %s, want %ds", i+1, got, secs)
		}
	}
}

func TestRestartOnFailureThenMaxRestarts(t *testing.T) {
	m := newTestManager(t, map[string]string{
		"crash": `{"bin":"/bin/sh","args":["-c","exit 7"],"restart":"on-failure","max_restarts":2,"autostart":true}`,
	}, nil)
	waitFor(t, "two restarts", 15*time.Second, func() bool {
		return stateOf(m, "crash").Restarts >= 2
	})
	waitFor(t, "stop after max_restarts", 15*time.Second, func() bool {
		s := stateOf(m, "crash")
		return s.State == string(StateStopped) && s.LastExit == 7
	})
	s := stateOf(m, "crash")
	if s.Restarts != 2 {
		t.Fatalf("restarts = %d, want 2 (no extra restarts after max_restarts)", s.Restarts)
	}
	if !strings.Contains(s.LastError, "max_restarts") && s.LastExit != 7 {
		t.Fatalf("unexpected snapshot %+v", s)
	}
}

func TestRestartAlwaysAfterCleanExitAdoptsAmpSelfUpdate(t *testing.T) {
	m := newTestManager(t, map[string]string{
		"ampish": `{"bin":"/bin/sh","args":["-c","exit 0"],"restart":"always","max_restarts":1,"autostart":true}`,
	}, nil)
	waitFor(t, "restart after clean exit", 10*time.Second, func() bool {
		return stateOf(m, "ampish").Restarts >= 1
	})
	s := stateOf(m, "ampish")
	if s.LastExit != 0 {
		t.Fatalf("last_exit = %d, want 0", s.LastExit)
	}
}

func TestStopAndStartUnit(t *testing.T) {
	m := newTestManager(t, map[string]string{
		"idle": `{"bin":"/bin/sleep","args":["30"],"restart":"always","autostart":true,"policy":"always"}`,
	}, nil)
	waitFor(t, "running", 5*time.Second, func() bool {
		return stateOf(m, "idle").State == string(StateRunning)
	})
	if err := m.StopUnit("idle"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "stopped", 10*time.Second, func() bool {
		s := stateOf(m, "idle")
		return s.State == string(StateStopped) && s.PID == 0
	})
	if err := m.Start("idle"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "running again", 5*time.Second, func() bool {
		return stateOf(m, "idle").State == string(StateRunning)
	})
	if err := m.Restart("idle"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "running after restart", 10*time.Second, func() bool {
		return stateOf(m, "idle").State == string(StateRunning)
	})
}

func TestMemoryGateBlocksHeavyUnit(t *testing.T) {
	m := newTestManager(t, map[string]string{
		"llm": `{"bin":"/bin/sleep","args":["30"],"restart":"always","autostart":true,"min_mem_mb":10000000}`,
	}, nil)
	waitFor(t, "blocked", 5*time.Second, func() bool {
		return stateOf(m, "llm").State == string(StateBlocked)
	})
	s := stateOf(m, "llm")
	if !strings.Contains(s.LastError, "insufficient memory") {
		t.Fatalf("expected memory gate message, got %+v", s)
	}
	if s.PID != 0 {
		t.Fatalf("blocked unit must not have a pid, got %d", s.PID)
	}
}

func TestIdlePauseAndWake(t *testing.T) {
	m := newTestManager(t, map[string]string{
		"lazy": `{"bin":"/bin/sleep","args":["30"],"restart":"always","autostart":true,"policy":"on-demand","idle_timeout_sec":1}`,
	}, nil)
	waitFor(t, "running", 5*time.Second, func() bool {
		return stateOf(m, "lazy").State == string(StateRunning)
	})
	waitFor(t, "paused", 10*time.Second, func() bool {
		return stateOf(m, "lazy").State == string(StatePaused)
	})
	m.Wake()
	waitFor(t, "running after wake", 5*time.Second, func() bool {
		return stateOf(m, "lazy").State == string(StateRunning)
	})
}

func TestIdlePauseDisabledByAlwaysPolicy(t *testing.T) {
	root := t.TempDir()
	cfg := config.Config{
		PigoRoot: root, AgentDir: filepath.Join(root, "agents"),
		Workspace: t.TempDir(), StateDir: t.TempDir(), LogDir: t.TempDir(),
		Policy: "always", LogCapByte: 1 << 20,
	}
	writeUnit(t, root, "keep", `{"bin":"/bin/sleep","args":["30"],"restart":"always","autostart":true,"policy":"on-demand","idle_timeout_sec":1}`)
	m := NewManager(cfg, nil)
	m.IdleTick = 50 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go m.Run(ctx)
	waitFor(t, "running", 5*time.Second, func() bool { return stateOf(m, "keep").State == string(StateRunning) })
	time.Sleep(700 * time.Millisecond)
	if s := stateOf(m, "keep"); s.State != string(StateRunning) {
		t.Fatalf("policy=always must not pause, got %s", s.State)
	}
}

func TestLayerGateBlocksUntilExtraReady(t *testing.T) {
	var ready atomic.Bool
	m := newTestManager(t, map[string]string{
		"agent": `{"bin":"/bin/sleep","args":["30"],"restart":"always","autostart":true,"requires_layers":["extra"]}`,
	}, ready.Load)
	waitFor(t, "blocked on layer", 5*time.Second, func() bool {
		return stateOf(m, "agent").State == string(StateBlocked)
	})
	ready.Store(true)
	waitFor(t, "running after layer ready", 15*time.Second, func() bool {
		return stateOf(m, "agent").State == string(StateRunning)
	})
}

func TestManifestValidation(t *testing.T) {
	root := t.TempDir()
	cases := map[string]string{
		"rel":     `{"bin":"amp"}`,
		"outside": `{"bin":"/workspace/evil.sh"}`,
		"restart": `{"bin":"/bin/sh","restart":"sometimes"}`,
		"policy":  `{"bin":"/bin/sh","policy":"whenever"}`,
	}
	for name, body := range cases {
		writeUnit(t, root, name, body)
	}
	loaded := Discover(filepath.Join(root, "agents"))
	if len(loaded) != len(cases) {
		t.Fatalf("loaded %d units, want %d", len(loaded), len(cases))
	}
	for _, l := range loaded {
		if l.Err == nil {
			t.Fatalf("%s: expected validation error", l.Name)
		}
	}
}

func TestLogRotationCap(t *testing.T) {
	dir := t.TempDir()
	w, err := OpenLog(dir, "u", 1000)
	if err != nil {
		t.Fatal(err)
	}
	line := strings.Repeat("x", 99) + "\n"
	for i := 0; i < 50; i++ {
		if _, err := w.Write([]byte(line)); err != nil {
			t.Fatal(err)
		}
	}
	if w.Size() > 1000 {
		t.Fatalf("log size %d exceeds cap", w.Size())
	}
	if _, err := os.Stat(filepath.Join(dir, "u.log.1")); err != nil {
		t.Fatalf("expected rotation file: %v", err)
	}
	lines, err := w.Tail(5)
	if err != nil || len(lines) != 5 {
		t.Fatalf("Tail = %d lines, err %v", len(lines), err)
	}
	w.Close()
}
