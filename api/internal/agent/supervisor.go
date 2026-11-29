package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"

	"github.com/pi-go/pi-go/api/internal/adapter"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/pi-go/pi-go/api/internal/config"
)

type State string

const (
	StateStopped  State = "stopped"
	StateStarting State = "starting"
	StateRunning  State = "running"
	StateBackoff  State = "backoff"
	StatePaused   State = "paused"
	StateBlocked  State = "blocked"
	StateInvalid  State = "invalid"
)

// Snapshot is what /api/status reports per unit.
type Snapshot struct {
	Name        string `json:"name"`
	State       string `json:"state"`
	PID         int    `json:"pid"`
	Restarts    int    `json:"restarts"`
	LastExit    int    `json:"last_exit"`
	LastError   string `json:"last_error,omitempty"`
	UptimeSec   int    `json:"uptime_sec"`
	StartedAt   string `json:"started_at,omitempty"`
	NextStartMs int64  `json:"next_start_in_ms,omitempty"`
	Policy      string `json:"policy"`
	Restart     string `json:"restart"`
	Autostart   bool   `json:"autostart"`
	MinMemMB    int    `json:"min_mem_mb,omitempty"`
	Description string `json:"description,omitempty"`
	ManifestErr string `json:"manifest_error,omitempty"`
}

type Unit struct {
	Name string
	Dir  string
	M    *Manifest
	Err  error

	log *Writer

	mu           sync.Mutex
	enabled      bool // false until Start() for non-autostart units
	state        State
	reason       string
	pid          int
	cmd          *exec.Cmd
	restarts     int
	lastExit     int
	lastErr      string
	startedAt    time.Time
	nextStart    time.Time
	userStopped  bool
	paused       bool
	lastActivity time.Time
	procCancel   context.CancelFunc

	wake chan struct{}
}

func (u *Unit) snapshot() Snapshot {
	u.mu.Lock()
	defer u.mu.Unlock()
	s := Snapshot{
		Name:      u.Name,
		State:     string(u.state),
		PID:       u.pid,
		Restarts:  u.restarts,
		LastExit:  u.lastExit,
		LastError: firstNonEmpty(u.lastErr, u.reason),
		Policy:    "on-demand",
	}
	if u.M != nil {
		s.Policy = u.M.Policy
		s.Restart = u.M.Restart
		s.Autostart = u.M.Autostart
		s.MinMemMB = u.M.MinMemMB
		s.Description = u.M.Description
	}
	if u.Err != nil {
		s.ManifestErr = u.Err.Error()
	}
	if !u.startedAt.IsZero() && u.state == StateRunning {
		s.StartedAt = u.startedAt.UTC().Format(time.RFC3339)
		s.UptimeSec = int(time.Since(u.startedAt).Seconds())
	}
	if u.state == StateBackoff && !u.nextStart.IsZero() {
		if d := time.Until(u.nextStart); d > 0 {
			s.NextStartMs = d.Milliseconds()
		}
	}
	return s
}

func (u *Unit) setState(s State, reason string) {
	u.mu.Lock()
	u.state = s
	u.reason = reason
	u.mu.Unlock()
}

func (u *Unit) logf(format string, a ...any) {
	if u.log == nil {
		return
	}
	fmt.Fprintf(u.log, "%s [%s] %s\n", time.Now().UTC().Format("2006-01-02T15:04:05Z"), u.Name, fmt.Sprintf(format, a...))
}

// Manager owns every unit plus idle/session bookkeeping.
type Manager struct {
	cfg   config.Config
	units map[string]*Unit
	order []string
	logs  map[string]*Writer

	sessions     atomic.Int32
	lastActivity atomic.Int64 // unix nano

	layerReady func() bool

	// IdleTick is the idle reaper period (15s in production, shorter in tests).
	IdleTick time.Duration

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	readyMu  sync.Mutex
	onReady  map[string]func(name string, at time.Time)
	readyHit map[string]bool
}

func NewManager(cfg config.Config, extraReady func() bool) *Manager {
	m := &Manager{
		cfg:        cfg,
		units:      map[string]*Unit{},
		logs:       map[string]*Writer{},
		layerReady: extraReady,
		onReady:    map[string]func(string, time.Time){},
		readyHit:   map[string]bool{},
		ctx:        context.Background(),
	}
	m.cancel = func() {}
	m.Touch()
	m.IdleTick = 15 * time.Second
	for _, l := range Discover(cfg.AgentDir) {
		u := &Unit{Name: l.Name, Dir: l.Dir, M: l.Manifest, Err: l.Err, wake: make(chan struct{}, 1)}
		if l.Manifest != nil && l.Manifest.Workdir == "" {
			l.Manifest.Workdir = cfg.Workspace
		}
		if l.Err == nil {
			u.enabled = l.Manifest.Autostart
			if w, err := OpenLog(cfg.LogDir, l.Name, cfg.LogCapByte); err != nil {
				u.Err = fmt.Errorf("log: %w", err)
			} else {
				u.log = w
				m.logs[l.Name] = w
			}
		}
		m.units[l.Name] = u
		m.order = append(m.order, l.Name)
	}
	return m
}

func (m *Manager) Config() config.Config { return m.cfg }

// OnReady registers a callback fired the first time a unit passes its health
// check after a start (used to record sshd readiness for cold-start timing).
func (m *Manager) OnReady(name string, fn func(name string, at time.Time)) {
	m.readyMu.Lock()
	m.onReady[name] = fn
	m.readyMu.Unlock()
}

func (m *Manager) Run(ctx context.Context) {
	m.ctx, m.cancel = context.WithCancel(ctx)
	for _, name := range m.order {
		u := m.units[name]
		if u.Err != nil {
			u.setState(StateInvalid, u.Err.Error())
			continue
		}
		if !u.M.Autostart {
			u.setState(StateStopped, "autostart disabled")
		}
		m.wg.Add(1)
		go func(u *Unit) {
			defer m.wg.Done()
			m.loop(u)
		}(u)
	}
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		m.reapIdle()
	}()
	<-m.ctx.Done()
	m.wg.Wait()
	for _, w := range m.logs {
		w.Close()
	}
}

func (m *Manager) Stop() { m.cancel() }

func (m *Manager) loop(u *Unit) {
	for m.ctx.Err() == nil {
		if !m.enabled(u) {
			if !m.waitWake(u, 0) {
				return
			}
			continue
		}
		if m.layerReady != nil && !m.layerReady() && len(u.M.Requires) > 0 {
			u.setState(StateBlocked, "waiting for rootfs layer: "+strings.Join(u.M.Requires, ","))
			if !m.waitWake(u, 10*time.Second) {
				return
			}
			continue
		}
		if msg, ok := m.admit(u); !ok {
			u.setState(StateBlocked, msg)
			u.logf("blocked: %s", msg)
			if !m.waitWake(u, 10*time.Second) {
				return
			}
			continue
		}
		ran, err, started := m.runOnce(u)
		if !started {
			// Start failure: treat like an immediate exit so backoff applies.
			err = errors.New("start failed: " + firstNonEmpty(u.snapshot().LastError, "unknown"))
		}
		if m.ctx.Err() != nil {
			return
		}
		if u.userStoppedNow() {
			u.setState(StateStopped, "stopped by request")
			if !m.waitWake(u, 0) {
				return
			}
			continue
		}
		if u.isPaused() {
			u.setState(StatePaused, "paused: idle")
			if !m.waitWake(u, 0) {
				return
			}
			continue
		}
		if !restartAllowed(u.M.Restart, err) {
			u.setState(StateStopped, "restart policy: "+u.M.Restart)
			if !m.waitWake(u, 0) {
				return
			}
			continue
		}
		attempt := m.bumpAttempt(u, ran)
		if attempt == 0 {
			u.setState(StateStopped, fmt.Sprintf("max_restarts %d reached", u.M.MaxRestarts))
			if !m.waitWake(u, 0) {
				return
			}
			continue
		}
		d := Backoff(attempt)
		u.mu.Lock()
		u.nextStart = time.Now().Add(d)
		u.mu.Unlock()
		u.setState(StateBackoff, fmt.Sprintf("restart %d in %s", attempt, d))
		if !m.waitWake(u, d) {
			return
		}
	}
}

// runOnce starts the unit and blocks until it exits. It returns the runtime,
// the wait error, and whether the process managed to start.
func (m *Manager) runOnce(u *Unit) (time.Duration, error, bool) {
	procCtx, cancel := context.WithCancel(m.ctx)
	cmd := exec.CommandContext(procCtx, u.M.Bin, u.M.Args...)
	cmd.Dir = u.M.Workdir
	cmd.Env = m.env(u.M.Env)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
	}
	cmd.WaitDelay = 8 * time.Second
	cmd.Stdout = &unitWriter{u: u, prefix: "out"}
	cmd.Stderr = &unitWriter{u: u, prefix: "err"}

	u.mu.Lock()
	u.state = StateStarting
	u.reason = ""
	u.procCancel = cancel
	u.mu.Unlock()

	if err := cmd.Start(); err != nil {
		cancel()
		u.mu.Lock()
		u.lastErr = err.Error()
		u.procCancel = nil
		u.mu.Unlock()
		u.logf("start failed: %v", err)
		return 0, err, false
	}
	u.mu.Lock()
	u.cmd = cmd
	u.pid = cmd.Process.Pid
	u.startedAt = time.Now()
	u.state = StateRunning
	u.mu.Unlock()
	u.logf("started pid %d: %s %s", cmd.Process.Pid, u.M.Bin, strings.Join(u.M.Args, " "))
	m.markNotReady(u.Name)

	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		m.healthLoop(u, procCtx, cmd, cancel)
	}()

	err := cmd.Wait()
	ran := time.Since(u.startedAt)
	u.mu.Lock()
	u.cmd = nil
	u.procCancel = nil
	u.pid = 0
	u.lastExit = exitCode(err)
	if err != nil {
		u.lastErr = err.Error()
	} else {
		u.lastErr = ""
	}
	u.mu.Unlock()
	if err != nil {
		u.logf("exited: %v after %s", err, ran.Round(time.Second))
	} else {
		u.logf("exited cleanly after %s", ran.Round(time.Second))
	}
	return ran, err, true
}

// bumpAttempt returns the ordinal of the restart about to happen, or 0 when
// max_restarts is exhausted. A process that stayed up past 60s restarts the
// ladder: amp self-updates hourly and those must not back off.
func (m *Manager) bumpAttempt(u *Unit, ran time.Duration) int {
	u.mu.Lock()
	defer u.mu.Unlock()
	base := u.restarts
	if ran > 60*time.Second {
		base = 0
	}
	next := base + 1
	if u.M.MaxRestarts > 0 && next > u.M.MaxRestarts {
		return 0
	}
	u.restarts = next
	return next
}

func restartAllowed(policy string, err error) bool {
	switch policy {
	case "always":
		return true
	case "on-failure":
		return err != nil
	default:
		return false
	}
}

func (m *Manager) enabled(u *Unit) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.enabled && !u.userStopped && !u.paused
}

func (u *Unit) userStoppedNow() bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.userStopped
}

func (u *Unit) isPaused() bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.paused
}

// waitWake blocks until woken, ctx ends, or d elapses (d == 0: no timeout).
func (m *Manager) waitWake(u *Unit, d time.Duration) bool {
	var timer <-chan time.Time
	if d > 0 {
		t := time.NewTimer(d)
		defer t.Stop()
		timer = t.C
	}
	select {
	case <-u.wake:
		return true
	case <-timer:
		return true
	case <-m.ctx.Done():
		return false
	}
}

func (m *Manager) env(extra map[string]string) []string {
	base := []string{
		"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
		"HOME=/root",
		"LANG=C.UTF-8",
		"TERM=xterm-256color",
		"PIGO_WORKSPACE=" + m.cfg.Workspace,
		"PIGO_ROOT=" + m.cfg.PigoRoot,
	}
	base = append(base, m.cfg.PiEnv()...)
	for k, v := range extra {
		base = append(base, k+"="+v)
	}
	return base
}

// ---- control API ----------------------------------------------------------

func (m *Manager) Start(name string) error {
	u, ok := m.units[name]
	if !ok {
		return fmt.Errorf("unknown unit %q", name)
	}
	if u.M == nil {
		return fmt.Errorf("unit %q has no valid manifest", name)
	}
	u.mu.Lock()
	u.enabled = true
	u.userStopped = false
	u.paused = false
	u.restarts = 0
	u.lastErr = ""
	u.state = StateStarting
	u.mu.Unlock()
	m.Touch()
	m.wakeUnit(u)
	return nil
}

func (m *Manager) StopUnit(name string) error {
	u, ok := m.units[name]
	if !ok {
		return fmt.Errorf("unknown unit %q", name)
	}
	u.mu.Lock()
	u.userStopped = true
	u.paused = false
	u.state = StateStopped
	u.reason = "stopped by request"
	cancel := u.procCancel
	u.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	m.wakeUnit(u)
	return nil
}

func (m *Manager) Restart(name string) error {
	if err := m.StopUnit(name); err != nil {
		return err
	}
	return m.Start(name)
}

func (m *Manager) wakeUnit(u *Unit) {
	select {
	case u.wake <- struct{}{}:
	default:
	}
}

func (m *Manager) pause(u *Unit) {
	u.mu.Lock()
	u.paused = true
	u.reason = "paused: idle"
	u.state = StatePaused
	cancel := u.procCancel
	u.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	m.wakeUnit(u)
	u.logf("paused after idle")
}

// Wake re-starts on-demand units; called by terminal/exec handlers.
func (m *Manager) Wake() {
	m.Touch()
	for _, name := range m.order {
		u := m.units[name]
		if u.M == nil || u.M.Policy != "on-demand" || !u.M.Autostart {
			continue
		}
		u.mu.Lock()
		paused := u.paused
		u.mu.Unlock()
		if paused {
			_ = m.Start(name)
		}
	}
}

func (m *Manager) Sessions() int { return int(m.sessions.Load()) }

func (m *Manager) SessionStart() {
	m.sessions.Add(1)
	m.Touch()
}

func (m *Manager) SessionEnd() {
	if m.sessions.Add(-1) < 0 {
		m.sessions.Store(0)
	}
	m.Touch()
}

func (m *Manager) Touch() { m.lastActivity.Store(time.Now().UnixNano()) }

func (m *Manager) LastActivity() time.Time { return time.Unix(0, m.lastActivity.Load()) }

func (m *Manager) reapIdle() {
	tick := m.IdleTick
	if tick <= 0 {
		tick = 15 * time.Second
	}
	t := time.NewTicker(tick)
	defer t.Stop()
	for {
		select {
		case <-t.C:
		case <-m.ctx.Done():
			return
		}
		if m.cfg.Policy != "on-demand" || m.sessions.Load() > 0 {
			continue
		}
		idleFor := time.Since(m.LastActivity())
		for _, name := range m.order {
			u := m.units[name]
			if u.M == nil || u.M.Policy != "on-demand" {
				continue
			}
			if idleFor < time.Duration(u.M.IdleTimeout)*time.Second {
				continue
			}
			u.mu.Lock()
			run := u.state == StateRunning && u.procCancel != nil
			u.mu.Unlock()
			if run {
				m.pause(u)
			}
		}
	}
}

func (m *Manager) Snapshots() []Snapshot {
	out := make([]Snapshot, 0, len(m.order))
	for _, name := range m.order {
		out = append(out, m.units[name].snapshot())
	}
	return out
}

func (m *Manager) Get(name string) (Snapshot, bool) {
	u, ok := m.units[name]
	if !ok {
		return Snapshot{}, false
	}
	return u.snapshot(), true
}

func (m *Manager) UnitNames() []string { return append([]string(nil), m.order...) }

// ChatSpec returns the chat transport configuration for an agent unit.
func (m *Manager) ChatSpec(name string) (adapter.Spec, bool) {
	u, ok := m.units[name]
	if !ok || u.M == nil {
		return adapter.Spec{}, false
	}
	return u.M.Chat, true
}

// AgentInfo is what the app shows when picking an agent for a new session.
type AgentInfo struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Bin         string `json:"bin"`
	Adapter     string `json:"adapter"`
	Configured  bool   `json:"chat_configured"`
	Installed   bool   `json:"installed"`
}

func (m *Manager) AgentInfos() []AgentInfo {
	out := make([]AgentInfo, 0, len(m.order))
	for _, name := range m.order {
		u := m.units[name]
		if u.M == nil {
			continue
		}
		_, err := os.Stat(u.M.Chat.Bin)
		out = append(out, AgentInfo{
			Name: name, Description: u.M.Description, Bin: u.M.Chat.Bin,
			Adapter: u.M.Chat.Adapter, Configured: u.M.Chat.Adapter != "auto" || len(u.M.Chat.Args) > 0,
			Installed: err == nil,
		})
	}
	return out
}

func (m *Manager) Tail(name string, n int) ([]string, error) {
	w, ok := m.logs[name]
	if !ok {
		return nil, fmt.Errorf("unknown unit %q", name)
	}
	return w.Tail(n)
}

func (m *Manager) readyState(name string, ok bool) {
	m.readyMu.Lock()
	cb := m.onReady[name]
	fresh := ok && !m.readyHit[name]
	if fresh {
		m.readyHit[name] = true
	}
	m.readyMu.Unlock()
	if fresh && cb != nil {
		cb(name, time.Now())
	}
}

func (m *Manager) markNotReady(name string) {
	m.readyMu.Lock()
	delete(m.readyHit, name)
	m.readyMu.Unlock()
}

// admit applies the memory gate: a unit that needs more memory than the phone
// has available is never started, so Android does not OOM-kill the shell.
func (m *Manager) admit(u *Unit) (string, bool) {
	if u.M.MinMemMB <= 0 {
		return "", true
	}
	avail, err := MemAvailableMB("/proc/meminfo")
	if err != nil {
		return "", true
	}
	if avail < u.M.MinMemMB {
		return fmt.Sprintf("insufficient memory: need %d MiB, available %d MiB", u.M.MinMemMB, avail), false
	}
	return "", true
}

// MemAvailableMB parses /proc/meminfo (readable inside proot; /proc/sys is not).
func MemAvailableMB(path string) (int, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	sc := newLineScanner(f)
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "MemAvailable:") {
			fields := strings.Fields(line)
			if len(fields) < 2 {
				break
			}
			kb, err := strconv.ParseInt(fields[1], 10, 64)
			if err != nil {
				return 0, err
			}
			return int(kb / 1024), nil
		}
	}
	return 0, errors.New("MemAvailable missing")
}

func exitCode(err error) int {
	if err == nil {
		return 0
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok {
			if ws.Signaled() {
				return 128 + int(ws.Signal())
			}
			return ws.ExitStatus()
		}
	}
	return -1
}

func firstNonEmpty(a ...string) string {
	for _, s := range a {
		if s != "" {
			return s
		}
	}
	return ""
}
