// Package session owns the chat side of Pi-go: one session is one project with
// its own directory, its own git repository, and its own long-lived agent
// process. Sessions never share files.
package session

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pi-go/pi-go/api/internal/adapter"
)

type Meta struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Agent        string `json:"agent"`
	Adapter      string `json:"adapter"`
	Model        string `json:"model"`
	Permission   string `json:"permission"`
	Repo         string `json:"repo"`
	CreatedAt    string `json:"created_at"`
	LastActiveAt string `json:"last_active_at"`
	State        string `json:"state"`
}

type SpecLookup func(name string) (adapter.Spec, bool)

type live struct {
	mu      sync.Mutex
	ad      adapter.Adapter
	cancel  context.CancelFunc
	running bool
}

type Manager struct {
	mu       sync.Mutex
	root     string
	stateDir string
	agentDir string
	sessions map[string]*Meta
	live     map[string]*live
	events   map[string][]adapter.Event
	subs     map[string]map[chan adapter.Event]struct{}
	seq      map[string]*atomic.Int64
	loaded   map[string]bool
	specs    SpecLookup
	// Env is appended to every agent process (e.g. PI_SELF_UPDATE_COMMAND).
	Env []string
	// NewAdapter overrides adapter construction; tests inject fakes.
	NewAdapter func(meta Meta, spec adapter.Spec) adapter.Adapter
	ctx        context.Context
	cancel     context.CancelFunc
}

const (
	maxRing       = 500
	maxTranscript = 8 << 20
)

func New(root, stateDir, agentDir string, specs SpecLookup) *Manager {
	ctx, cancel := context.WithCancel(context.Background())
	m := &Manager{
		root: root, stateDir: stateDir, agentDir: agentDir,
		sessions: map[string]*Meta{}, live: map[string]*live{},
		events: map[string][]adapter.Event{},
		subs:   map[string]map[chan adapter.Event]struct{}{},
		seq:    map[string]*atomic.Int64{},
		loaded: map[string]bool{},
		specs:  specs, ctx: ctx, cancel: cancel,
	}
	raw, err := os.ReadFile(filepath.Join(stateDir, "sessions.json"))
	if err == nil {
		var list []Meta
		if json.Unmarshal(raw, &list) == nil {
			for i := range list {
				s := list[i]
				s.State = "idle"
				m.sessions[s.ID] = &s
				m.seq[s.ID] = &atomic.Int64{}
			}
		}
	}
	return m
}

func (m *Manager) Close() {
	m.cancel()
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, l := range m.live {
		l.ad.Close()
	}
}

var slugRe = regexp.MustCompile(`[^a-z0-9]+`)

func slug(name string) string {
	s := strings.Trim(slugRe.ReplaceAllString(strings.ToLower(name), "-"), "-")
	if s == "" {
		s = "session"
	}
	if len(s) > 32 {
		s = s[:32]
	}
	return s
}

func randomSuffix() string {
	var b [3]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%06d", time.Now().UnixNano()%1e6)
	}
	return hex.EncodeToString(b[:])
}

var permissions = map[string]bool{"readonly": true, "workspace": true, "full": true}

func (m *Manager) Create(name, agentName, model, permission string) (Meta, error) {
	if strings.TrimSpace(name) == "" {
		return Meta{}, errors.New("name is required")
	}
	if permission == "" {
		permission = "workspace"
	}
	if !permissions[permission] {
		return Meta{}, fmt.Errorf("permission must be readonly, workspace or full (got %q)", permission)
	}
	spec, ok := m.specs(agentName)
	if !ok {
		return Meta{}, fmt.Errorf("unknown agent %q", agentName)
	}
	kind := adapter.Choose(m.ctx, spec)
	id := slug(name) + "-" + randomSuffix()
	dir := filepath.Join(m.root, id)
	repo := filepath.Join(dir, "repo")
	if err := os.MkdirAll(repo, 0o750); err != nil {
		return Meta{}, err
	}
	if err := gitInit(repo); err != nil {
		_ = os.RemoveAll(dir)
		return Meta{}, err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	s := &Meta{ID: id, Name: strings.TrimSpace(name), Agent: agentName, Adapter: kind,
		Model: model, Permission: permission, Repo: repo, CreatedAt: now, LastActiveAt: now, State: "idle"}
	m.mu.Lock()
	m.sessions[id] = s
	m.seq[id] = &atomic.Int64{}
	_ = m.persistLocked()
	m.mu.Unlock()
	return *s, nil
}

func gitInit(repo string) error {
	git, err := exec.LookPath("git")
	if err != nil {
		return errors.New("git missing in rootfs: each session needs its own repository")
	}
	cmd := exec.Command(git, "init", "-q")
	cmd.Dir = repo
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git init: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (m *Manager) persistLocked() error {
	list := make([]Meta, 0, len(m.sessions))
	for _, s := range m.sessions {
		list = append(list, *s)
	}
	raw, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(m.stateDir, 0o750); err != nil {
		return err
	}
	tmp := filepath.Join(m.stateDir, "sessions.json.tmp")
	if err := os.WriteFile(tmp, raw, 0o640); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(m.stateDir, "sessions.json"))
}

func (m *Manager) List() []Meta {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Meta, 0, len(m.sessions))
	for _, s := range m.sessions {
		out = append(out, *s)
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j].CreatedAt > out[j-1].CreatedAt; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

func (m *Manager) Get(id string) (Meta, bool) {
	m.mu.Lock()
	s, ok := m.sessions[id]
	needLoad := ok && !m.loaded[id]
	m.mu.Unlock()
	if needLoad {
		_ = m.LoadTranscript(id)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !ok {
		return Meta{}, false
	}
	return *s, true
}

func (m *Manager) Update(id, model, permission string) (Meta, error) {
	if permission != "" && !permissions[permission] {
		return Meta{}, fmt.Errorf("bad permission %q", permission)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[id]
	if !ok {
		return Meta{}, errors.New("unknown session")
	}
	if model != "" {
		s.Model = model
	}
	if permission != "" {
		s.Permission = permission
	}
	_ = m.persistLocked()
	return *s, nil
}

func (m *Manager) setState(id, state string) {
	m.mu.Lock()
	if s, ok := m.sessions[id]; ok {
		s.State = state
		s.LastActiveAt = time.Now().UTC().Format(time.RFC3339)
	}
	m.mu.Unlock()
}

func (m *Manager) clearBusy(id string) {
	m.mu.Lock()
	l := m.live[id]
	m.mu.Unlock()
	if l != nil {
		l.mu.Lock()
		l.running = false
		l.cancel = nil
		l.mu.Unlock()
	}
}

func (m *Manager) emitCb(id string) adapter.Emit {
	return func(ev adapter.Event) {
		m.mu.Lock()
		counter := m.seq[id]
		if counter == nil {
			counter = &atomic.Int64{}
			m.seq[id] = counter
		}
		ev.Seq = counter.Add(1)
		ev.At = time.Now().UTC().Format(time.RFC3339)
		ring := append(m.events[id], ev)
		if len(ring) > maxRing {
			ring = ring[len(ring)-maxRing:]
		}
		m.events[id] = ring
		for ch := range m.subs[id] {
			select {
			case ch <- ev:
			default:
			}
		}
		m.mu.Unlock()
		if ev.Type == "status" {
			switch ev.State {
			case "idle", "exited", "interrupted":
				m.setState(id, "idle")
				m.clearBusy(id)
			case "running":
				m.setState(id, "running")
			}
		}
		m.appendTranscript(id, ev)
	}
}

func (m *Manager) appendTranscript(id string, ev adapter.Event) {
	path := filepath.Join(m.root, id, "transcript.jsonl")
	if fi, err := os.Stat(path); err == nil && fi.Size() > maxTranscript {
		_ = os.Rename(path, path+".1")
	}
	raw, err := json.Marshal(ev)
	if err != nil {
		return
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o640)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(raw, '\n'))
}

// LoadTranscript seeds the ring from disk so a restarted control plane still
// shows history in the chat page.
func (m *Manager) LoadTranscript(id string) error {
	raw, err := os.ReadFile(filepath.Join(m.root, id, "transcript.jsonl"))
	if err != nil {
		m.mu.Lock()
		m.loaded[id] = true
		m.mu.Unlock()
		return err
	}
	var ring []adapter.Event
	var maxSeq int64
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var ev adapter.Event
		if json.Unmarshal([]byte(line), &ev) != nil {
			continue
		}
		ring = append(ring, ev)
		if ev.Seq > maxSeq {
			maxSeq = ev.Seq
		}
	}
	if len(ring) > maxRing {
		ring = ring[len(ring)-maxRing:]
	}
	m.mu.Lock()
	if !m.loaded[id] {
		m.events[id] = ring
		if c := m.seq[id]; c != nil {
			c.Store(maxSeq)
		}
		m.loaded[id] = true
	}
	m.mu.Unlock()
	return nil
}

func (m *Manager) Subscribe(id string, since int64) ([]adapter.Event, <-chan adapter.Event, func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ch := make(chan adapter.Event, 128)
	if m.subs[id] == nil {
		m.subs[id] = map[chan adapter.Event]struct{}{}
	}
	m.subs[id][ch] = struct{}{}
	var replay []adapter.Event
	for _, ev := range m.events[id] {
		if ev.Seq > since {
			replay = append(replay, ev)
		}
	}
	unsub := func() {
		m.mu.Lock()
		if subs, ok := m.subs[id]; ok {
			delete(subs, ch)
			if len(subs) == 0 {
				delete(m.subs, id)
			}
		}
		m.mu.Unlock()
	}
	return replay, ch, unsub
}

func (m *Manager) Events(id string) []adapter.Event {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]adapter.Event(nil), m.events[id]...)
}

func (m *Manager) adapterFor(id string) (adapter.Adapter, *live, Meta, error) {
	m.mu.Lock()
	metaPtr, ok := m.sessions[id]
	if !ok {
		m.mu.Unlock()
		return nil, nil, Meta{}, errors.New("unknown session")
	}
	snapshot := *metaPtr
	l := m.live[id]
	if l == nil {
		spec, ok := m.specs(snapshot.Agent)
		if !ok {
			m.mu.Unlock()
			return nil, nil, Meta{}, fmt.Errorf("agent %q is no longer installed", snapshot.Agent)
		}
		var ad adapter.Adapter
		if m.NewAdapter != nil {
			ad = m.NewAdapter(snapshot, spec)
		} else if snapshot.Adapter == "rpc" {
			ad = adapter.NewRPC(spec, snapshot.ID, adapter.RPCOptions{
				SessionDir: filepath.Join(snapshot.Repo, ".sessions"),
				AgentDir:   m.agentDir,
				Permission: snapshot.Permission,
				Model:      snapshot.Model,
			})
		} else {
			ad = adapter.New(snapshot.Adapter, spec)
		}
		l = &live{ad: ad}
		m.live[id] = l
	}
	m.mu.Unlock()
	return l.ad, l, snapshot, nil
}

// Send submits a message. While a turn runs, RPC adapters accept it natively as
// steer (default) or follow_up instead of queueing it ourselves.
func (m *Manager) Send(id, prompt, mode string) error {
	if strings.TrimSpace(prompt) == "" {
		return errors.New("prompt is empty")
	}
	ad, l, meta, err := m.adapterFor(id)
	if err != nil {
		return err
	}
	emit := m.emitCb(id)
	l.mu.Lock()
	busy := l.running
	if !busy {
		l.running = true
	}
	l.mu.Unlock()
	if busy {
		ij, ok := ad.(adapter.Interjector)
		if !ok {
			return errors.New("session is busy; interrupt it first")
		}
		if mode == "follow_up" {
			if err := ij.FollowUp(prompt); err != nil {
				return err
			}
			emit(adapter.Event{Type: "user_message", Text: prompt, State: "follow_up"})
			return nil
		}
		if err := ij.Steer(prompt); err != nil {
			return err
		}
		emit(adapter.Event{Type: "user_message", Text: prompt, State: "steered"})
		return nil
	}

	ctx, cancel := context.WithCancel(m.ctx)
	l.mu.Lock()
	l.cancel = cancel
	l.mu.Unlock()
	emit(adapter.Event{Type: "user_message", Text: prompt})
	m.setState(id, "running")
	req := adapter.Request{SessionID: id, Repo: meta.Repo, Model: meta.Model, Permission: meta.Permission, Env: m.Env}

	go func() {
		defer cancel()
		defer func() {
			if ad.Kind() != "rpc" {
				m.clearBusy(id)
			}
		}()
		err := ad.Turn(ctx, req, prompt, emit)
		if err != nil && !errors.Is(err, context.Canceled) {
			emit(adapter.Event{Type: "error", Text: err.Error()})
			m.clearBusy(id)
			m.setState(id, "idle")
			emit(adapter.Event{Type: "status", State: "idle"})
			return
		}
		switch ad.Kind() {
		case "rpc":
			// Running state is driven by agent_settled events.
		case "pty":
			emit(adapter.Event{Type: "status", State: "interactive"})
		default:
			emit(adapter.Event{Type: "turn_end"})
			emit(adapter.Event{Type: "status", State: "idle"})
		}
	}()
	return nil
}

func (m *Manager) Turn(id, prompt string) error { return m.Send(id, prompt, "") }

func (m *Manager) Interrupt(id string) error {
	ad, _, _, err := m.adapterFor(id)
	if err != nil {
		return err
	}
	if err := ad.Interrupt(); err != nil {
		return err
	}
	m.emitCb(id)(adapter.Event{Type: "status", State: "interrupted"})
	return nil
}

func (m *Manager) ClearQueue(id string) (string, error) {
	ad, _, _, err := m.adapterFor(id)
	if err != nil {
		return "", err
	}
	cl, ok := ad.(interface{ ClearQueue() (string, error) })
	if !ok {
		return "", errors.New("queue control needs an rpc session")
	}
	return cl.ClearQueue()
}

func (m *Manager) RespondUI(id, requestID string, payload map[string]any) error {
	ad, _, _, err := m.adapterFor(id)
	if err != nil {
		return err
	}
	ui, ok := ad.(adapter.UIController)
	if !ok {
		return errors.New("this agent has no extension UI channel")
	}
	return ui.RespondUI(requestID, payload)
}

func (m *Manager) SetModel(id, model string) error {
	ad, _, meta, err := m.adapterFor(id)
	if err != nil {
		return err
	}
	if mc, ok := ad.(adapter.ModelController); ok {
		if err := mc.SetModel(model); err != nil {
			return err
		}
	}
	if _, err := m.Update(id, model, ""); err != nil {
		return err
	}
	_ = meta
	return nil
}

func (m *Manager) SetThinking(id, level string) error {
	ad, _, _, err := m.adapterFor(id)
	if err != nil {
		return err
	}
	if mc, ok := ad.(adapter.ModelController); ok {
		return mc.SetThinking(level)
	}
	return nil
}

func (m *Manager) Write(id string, p []byte) error {
	ad, _, _, err := m.adapterFor(id)
	if err != nil {
		return err
	}
	if ad.Kind() != "pty" {
		return errors.New("raw input requires a pty session")
	}
	return ad.Write(p)
}

func (m *Manager) Resize(id string, cols, rows int) error {
	ad, _, _, err := m.adapterFor(id)
	if err != nil {
		return err
	}
	return ad.Resize(cols, rows)
}

func (m *Manager) Stop(id string) {
	m.mu.Lock()
	l := m.live[id]
	delete(m.live, id)
	m.mu.Unlock()
	if l != nil {
		l.mu.Lock()
		cancel := l.cancel
		l.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		l.ad.Close()
	}
	m.setState(id, "idle")
}

func (m *Manager) Root() string { return m.root }

func (m *Manager) AgentDir() string { return m.agentDir }
