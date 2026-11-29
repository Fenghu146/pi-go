package session

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pi-go/pi-go/api/internal/adapter"
)

type fakeAdapter struct {
	mu       sync.Mutex
	turns    int
	steers   []string
	follows  []string
	release  chan struct{}
	finished chan struct{}
}

func newFake() *fakeAdapter {
	return &fakeAdapter{release: make(chan struct{}), finished: make(chan struct{}, 8)}
}

func (f *fakeAdapter) Kind() string { return "headless" }

func (f *fakeAdapter) Turn(ctx context.Context, req adapter.Request, prompt string, emit adapter.Emit) error {
	f.mu.Lock()
	f.turns++
	f.mu.Unlock()
	emit(adapter.Event{Type: "status", State: "running"})
	select {
	case <-f.release:
	case <-ctx.Done():
		return ctx.Err()
	}
	emit(adapter.Event{Type: "assistant_delta", Text: "done: " + prompt})
	emit(adapter.Event{Type: "turn_end"})
	return nil
}

func (f *fakeAdapter) Steer(text string) error {
	f.mu.Lock()
	f.steers = append(f.steers, text)
	f.mu.Unlock()
	f.finished <- struct{}{}
	return nil
}

func (f *fakeAdapter) FollowUp(text string) error {
	f.mu.Lock()
	f.follows = append(f.follows, text)
	f.mu.Unlock()
	return nil
}

func (f *fakeAdapter) Write([]byte) error    { return nil }
func (f *fakeAdapter) Resize(int, int) error { return nil }
func (f *fakeAdapter) Interrupt() error      { return nil }
func (f *fakeAdapter) Close()                {}

func newTestManager(t *testing.T, fake *fakeAdapter) *Manager {
	t.Helper()
	root := t.TempDir()
	m := New(filepath.Join(root, "sessions"), filepath.Join(root, "state"), filepath.Join(root, "agent"),
		func(name string) (adapter.Spec, bool) {
			return adapter.Spec{Bin: "/bin/true", Adapter: "headless", Args: []string{"{prompt}"}}, true
		})
	m.NewAdapter = func(meta Meta, spec adapter.Spec) adapter.Adapter { return fake }
	t.Cleanup(m.Close)
	return m
}

func TestCreateSessionGivesEachProjectItsOwnRepo(t *testing.T) {
	m := newTestManager(t, newFake())
	a, err := m.Create("demo", "pi", "anthropic/x", "workspace")
	if err != nil {
		t.Fatal(err)
	}
	b, err := m.Create("demo", "pi", "anthropic/x", "workspace")
	if err != nil {
		t.Fatal(err)
	}
	if a.ID == b.ID {
		t.Fatalf("session ids collide: %s", a.ID)
	}
	if a.Repo == b.Repo {
		t.Fatalf("sessions share a repo: %s", a.Repo)
	}
	for _, repo := range []string{a.Repo, b.Repo} {
		if fi, err := os.Stat(filepath.Join(repo, ".git")); err != nil || !fi.IsDir() {
			t.Fatalf("expected git repo at %s: %v", repo, err)
		}
	}
	if _, err := m.Create("", "pi", "", "workspace"); err == nil {
		t.Fatal("empty name accepted")
	}
	if _, err := m.Create("x", "pi", "", "root"); err == nil {
		t.Fatal("unknown permission accepted")
	}
}

func TestSendIsAcceptedAndBusySendBecomesSteer(t *testing.T) {
	fake := newFake()
	m := newTestManager(t, fake)
	meta, err := m.Create("proj", "pi", "anthropic/x", "workspace")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Turn(meta.ID, "first"); err != nil {
		t.Fatal(err)
	}
	waitState(t, m, meta.ID, "running")
	if err := m.Send(meta.ID, "actually do this", ""); err != nil {
		t.Fatalf("busy send should steer, got %v", err)
	}
	fake.mu.Lock()
	steers := append([]string(nil), fake.steers...)
	fake.mu.Unlock()
	if len(steers) != 1 || steers[0] != "actually do this" {
		t.Fatalf("steers = %v", steers)
	}
	if err := m.Send(meta.ID, "later", "follow_up"); err != nil {
		t.Fatal(err)
	}
	fake.mu.Lock()
	follows := len(fake.follows)
	fake.mu.Unlock()
	if follows != 1 {
		t.Fatalf("follow_up not forwarded: %v", fake.follows)
	}
	close(fake.release)
	waitState(t, m, meta.ID, "idle")
	if err := m.Send(meta.ID, "second", ""); err != nil {
		t.Fatalf("send after idle: %v", err)
	}
	waitState(t, m, meta.ID, "idle")
}

func TestEventsPersistAndReplay(t *testing.T) {
	fake := newFake()
	close(fake.release)
	m := newTestManager(t, fake)
	meta, err := m.Create("persist", "pi", "", "workspace")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Turn(meta.ID, "hello"); err != nil {
		t.Fatal(err)
	}
	waitState(t, m, meta.ID, "idle")
	deadline := time.Now().Add(3 * time.Second)
	for {
		evs := m.Events(meta.ID)
		if len(evs) >= 4 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("expected persisted events, got %+v", evs)
		}
		time.Sleep(20 * time.Millisecond)
	}
	// A fresh manager (control plane restart) must reload history from disk.
	m2 := New(m.root, m.stateDir, m.agentDir, func(string) (adapter.Spec, bool) { return adapter.Spec{}, true })
	defer m2.Close()
	if _, ok := m2.Get(meta.ID); !ok {
		t.Fatal("session metadata did not survive restart")
	}
	evs := m2.Events(meta.ID)
	if len(evs) == 0 {
		t.Fatal("transcript not replayed after restart")
	}
	var sawUser, sawText bool
	for _, ev := range evs {
		switch ev.Type {
		case "user_message":
			sawUser = ev.Text == "hello"
		case "assistant_delta":
			sawText = strings.Contains(ev.Text, "done: hello")
		}
	}
	if !sawUser || !sawText {
		t.Fatalf("transcript missing entries: %+v", evs)
	}
}

func waitState(t *testing.T, m *Manager, id, want string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if meta, ok := m.Get(id); ok && meta.State == want {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	meta, _ := m.Get(id)
	t.Fatalf("state = %q, want %q", meta.State, want)
}
