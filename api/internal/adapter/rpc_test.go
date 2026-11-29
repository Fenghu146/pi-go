package adapter

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestPiRPCLive exercises the adapter against a real `pi` binary. It is opt-in
// (PIGO_LIVE_PI=1) because CI images do not ship Pi; the orb and a phone do.
func TestPiRPCLive(t *testing.T) {
	if os.Getenv("PIGO_LIVE_PI") != "1" {
		t.Skip("set PIGO_LIVE_PI=1 with pi installed to run the live protocol test")
	}
	bin, err := exec.LookPath("pi")
	if err != nil {
		t.Skip("pi not found")
	}
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	opts := RPCOptions{
		SessionDir: filepath.Join(root, "sessions"),
		AgentDir:   filepath.Join(root, "agent"),
		Permission: "readonly",
	}
	r := NewRPC(Spec{Bin: bin, Adapter: "rpc"}, "pigo-live", opts)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	var mu sync.Mutex
	var events []Event
	emit := func(ev Event) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	}
	req := Request{SessionID: "pigo-live", Repo: repo, Permission: "readonly"}
	if err := r.Start(ctx, req, emit); err != nil {
		t.Fatalf("start: %v", err)
	}
	defer r.Close()

	state, err := r.State()
	if err != nil {
		t.Fatalf("get_state: %v", err)
	}
	if !strings.Contains(string(state), "sessionId") {
		t.Fatalf("unexpected get_state payload: %s", state)
	}

	// No model is configured in a bare agent dir, so the prompt must be
	// rejected by Pi rather than hanging our Turn.
	done := make(chan error, 1)
	go func() { done <- r.Turn(ctx, req, "hello", emit) }()
	select {
	case err := <-done:
		if err == nil {
			t.Log("prompt accepted (a model is configured)")
		} else if !strings.Contains(strings.ToLower(err.Error()), "model") {
			t.Fatalf("unexpected prompt error: %v", err)
		}
	case <-time.After(45 * time.Second):
		t.Fatal("Turn hung; RPC framing or response correlation is broken")
	}

	mu.Lock()
	defer mu.Unlock()
	for _, ev := range events {
		if ev.Type == "log" && strings.Contains(ev.Text, "\u2028") {
			t.Fatalf("raw separator leaked into a log event: %q", ev.Text)
		}
	}
}

func TestMapPiEventShapes(t *testing.T) {
	cases := []struct {
		line string
		want string
		text string
	}{
		{`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"Hi"}}`, "assistant_delta", "Hi"},
		{`{"type":"tool_execution_start","toolCallId":"c1","toolName":"bash","args":{"command":"ls"}}`, "tool_call", "ls"},
		{`{"type":"tool_execution_end","toolCallId":"c1","result":{"content":[{"type":"text","text":"ok"}]},"isError":false}`, "tool_result", "ok"},
		{`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"done"}]}}`, "assistant_message", "done"},
		{`{"type":"agent_settled","aborted":false}`, "turn_end", ""},
		{`{"type":"extension_ui_request","id":"u1","method":"confirm","title":"ok?"}`, "ui_request", "confirm"},
	}
	for _, c := range cases {
		evs := mapPiEvent([]byte(c.line))
		if len(evs) == 0 {
			t.Fatalf("no events for %s", c.line)
		}
		var found *Event
		for i := range evs {
			if evs[i].Type == c.want {
				found = &evs[i]
				break
			}
		}
		if found == nil {
			t.Fatalf("%s: no %s event in %+v", c.line, c.want, evs)
		}
		if c.text != "" && !strings.Contains(found.Text+found.Input+found.Output, c.text) {
			t.Fatalf("%s: expected %q in %+v", c.line, c.text, *found)
		}
	}
}

func TestMapPiEventKeepsUnicodeSeparators(t *testing.T) {
	line := `{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"a\u2028b\u2029c"}]}}`
	evs := mapPiEvent([]byte(line))
	if len(evs) != 1 || evs[0].Text != "a\u2028b\u2029c" {
		t.Fatalf("separators mangled: %+v", evs)
	}
}
