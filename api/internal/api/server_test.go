package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pi-go/pi-go/api/internal/adapter"
	"github.com/pi-go/pi-go/api/internal/agent"
	"github.com/pi-go/pi-go/api/internal/config"
	"github.com/pi-go/pi-go/api/internal/plugin"
	"github.com/pi-go/pi-go/api/internal/session"
	"github.com/pi-go/pi-go/api/internal/state"
)

type harness struct {
	srv   *httptest.Server
	token string
	cfg   config.Config
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	root := t.TempDir()
	ws := filepath.Join(root, "workspace")
	for _, d := range []string{ws, filepath.Join(ws, "sessions"), filepath.Join(ws, ".pi"), filepath.Join(root, "state"), filepath.Join(root, "logs")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	agentsDir := filepath.Join(root, "agents.d")
	unit := filepath.Join(agentsDir, "pi")
	if err := os.MkdirAll(unit, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `{"bin":"/bin/sh","args":["-c","sleep 30"],"restart":"always","autostart":true,
		"chat":{"adapter":"headless","args":["-p","{prompt}"],"stream_format":"jsonl"}}`
	if err := os.WriteFile(filepath.Join(unit, "manifest.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	tokenFile := filepath.Join(root, "token")
	if err := os.WriteFile(tokenFile, []byte("s3cret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{
		Listen: "127.0.0.1:0", PigoRoot: root, AgentDir: agentsDir,
		Workspace: ws, StateDir: filepath.Join(root, "state"), LogDir: filepath.Join(root, "logs"),
		TokenFile: tokenFile, Policy: "on-demand", SSHPort: 2222, LogCapByte: 1 << 20,
		APKVersion: "0.1.0-debug", SessionsDir: filepath.Join(ws, "sessions"),
		PiAgentDir: filepath.Join(ws, ".pi"), PiBin: "/bin/true",
	}
	store := state.Open(cfg.StateDir)
	layers := state.NewLayers(filepath.Join(root, "layers.json"))
	mgr := agent.NewManager(cfg, func() bool { return true })
	sess := session.New(cfg.SessionsDir, cfg.StateDir, cfg.PiAgentDir, mgr.ChatSpec)
	sess.NewAdapter = func(meta session.Meta, spec adapter.Spec) adapter.Adapter { return nopAdapter{} }
	plug := plugin.Load(filepath.Join(cfg.PiAgentDir, "settings.json"), filepath.Join(cfg.StateDir, "plugins.json"), ws, "/bin/true")
	apiSrv := New(cfg, mgr, store, layers, sess, plug)
	ts := httptest.NewServer(apiSrv.Handler())
	t.Cleanup(func() {
		ts.Close()
		sess.Close()
	})
	return &harness{srv: ts, token: "s3cret", cfg: cfg}
}

type nopAdapter struct{}

func (nopAdapter) Kind() string { return "headless" }
func (nopAdapter) Turn(ctx context.Context, req adapter.Request, prompt string, emit adapter.Emit) error {
	emit(adapter.Event{Type: "assistant_delta", Text: "ok"})
	return nil
}
func (nopAdapter) Write([]byte) error    { return nil }
func (nopAdapter) Resize(int, int) error { return nil }
func (nopAdapter) Interrupt() error      { return nil }
func (nopAdapter) Close()                {}

func (h *harness) do(t *testing.T, method, path string, body any, withToken bool) (*http.Response, map[string]any) {
	t.Helper()
	var buf *bytes.Buffer
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		buf = bytes.NewBuffer(raw)
	} else {
		buf = bytes.NewBuffer(nil)
	}
	req, err := http.NewRequest(method, h.srv.URL+path, buf)
	if err != nil {
		t.Fatal(err)
	}
	if withToken {
		req.Header.Set("X-Pigo-Token", h.token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	resp.Body.Close()
	return resp, out
}

func TestStatusIsReadableWithoutToken(t *testing.T) {
	h := newHarness(t)
	resp, body := h.do(t, "GET", "/api/status", nil, false)
	if resp.StatusCode != 200 {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	versions, _ := body["versions"].(map[string]any)
	if versions["control"] != config.Version {
		t.Fatalf("control version missing: %v", body["versions"])
	}
	if versions["apk"] != "0.1.0-debug" {
		t.Fatalf("apk version = %v", versions["apk"])
	}
}

func TestWritesRequireToken(t *testing.T) {
	h := newHarness(t)
	resp, _ := h.do(t, "POST", "/api/exec", map[string]any{"cmd": "echo hi"}, false)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", resp.StatusCode)
	}
	resp, body := h.do(t, "POST", "/api/exec", map[string]any{"cmd": "echo hi", "cwd": h.cfg.Workspace}, true)
	if resp.StatusCode != 200 {
		t.Fatalf("exec = %d %v", resp.StatusCode, body)
	}
	if !strings.Contains(body["output"].(string), "hi") {
		t.Fatalf("output = %v", body["output"])
	}
	if body["exit"].(float64) != 0 {
		t.Fatalf("exit = %v", body["exit"])
	}
}

func TestExecRejectsPathsOutsideWorkspace(t *testing.T) {
	h := newHarness(t)
	for _, cwd := range []string{"/etc", "/workspace/../etc", "/"} {
		resp, body := h.do(t, "POST", "/api/exec", map[string]any{"cmd": "id", "cwd": cwd}, true)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("cwd %q accepted: %d %v", cwd, resp.StatusCode, body)
		}
		if body["error"] != "path_rejected" {
			t.Fatalf("cwd %q error = %v", cwd, body["error"])
		}
	}
}

func TestSessionLifecycleOverHTTP(t *testing.T) {
	h := newHarness(t)
	resp, created := h.do(t, "POST", "/api/sessions", map[string]any{
		"name": "demo project", "agent": "pi", "model": "anthropic/x", "permission": "readonly",
	}, true)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create = %d %v", resp.StatusCode, created)
	}
	id, _ := created["id"].(string)
	if id == "" || !strings.HasPrefix(id, "demo-project-") {
		t.Fatalf("bad id %v", created)
	}
	resp, list := h.do(t, "GET", "/api/sessions", nil, false)
	if resp.StatusCode != 200 {
		t.Fatalf("list = %d", resp.StatusCode)
	}
	if n := len(list["sessions"].([]any)); n != 1 {
		t.Fatalf("sessions = %d", n)
	}
	resp, body := h.do(t, "POST", "/api/sessions/"+id+"/messages", map[string]any{"text": "hello"}, true)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("message = %d %v", resp.StatusCode, body)
	}
	resp, _ = h.do(t, "POST", "/api/sessions/"+id+"/messages", map[string]any{"text": "hi"}, false)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("message without token = %d", resp.StatusCode)
	}
	resp, cfgBody := h.do(t, "POST", "/api/sessions/"+id, map[string]any{"permission": "nope"}, true)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad permission accepted: %d %v", resp.StatusCode, cfgBody)
	}
}

func TestPluginEndpointsRejectBadSource(t *testing.T) {
	h := newHarness(t)
	resp, body := h.do(t, "POST", "/api/plugins/action", map[string]any{
		"action": "install", "source": "--force",
	}, true)
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("bad source = %d %v", resp.StatusCode, body)
	}
	if !strings.Contains(body["error"].(string), "npm:") {
		t.Fatalf("error should explain allowed sources: %v", body)
	}
}
