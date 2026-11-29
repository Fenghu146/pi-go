// Package adapter is the seam between the chat UI and whatever the target
// agent CLI offers. Two implementations exist:
//
//	HeadlessAdapter - the agent has a non-interactive / JSON mode
//	                  (-x, -p, --print, --output-format). Preferred.
//	PtyAdapter      - the agent only ships a TUI; we host it in a pty and the
//	                  chat page degrades to terminal + input forwarding.
//
// Which one is used is decided at runtime (Detect) and can be pinned per agent
// in agents.d/<name>/manifest.json ("chat": {"adapter": "headless"|"pty"}).
// The UI never knows the difference: it renders the normalized Event stream.
package adapter

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/creack/pty"
)

type Event struct {
	Seq    int64  `json:"seq"`
	Type   string `json:"type"` // status|assistant_delta|assistant_message|tool_call|tool_result|log|pty_data|error|turn_end
	At     string `json:"at"`
	Text   string `json:"text,omitempty"`
	Tool   string `json:"tool,omitempty"`
	CallID string `json:"call_id,omitempty"`
	Input  string `json:"input,omitempty"`
	Output string `json:"output,omitempty"`
	State  string `json:"state,omitempty"`
	Data   string `json:"data,omitempty"` // base64 pty bytes
}

type Emit func(Event)

type Request struct {
	SessionID  string
	Repo       string
	Model      string
	Permission string // readonly | workspace | full
	Env        []string
}

// Adapter is transport-agnostic from the UI's point of view: one Turn per user
// message, with events emitted as they arrive.
type Adapter interface {
	Kind() string
	Turn(ctx context.Context, req Request, prompt string, emit Emit) error
	Write(p []byte) error
	Resize(cols, rows int) error
	Interrupt() error
	Close()
}

// Spec is the per-agent chat configuration from the manifest.
type Spec struct {
	Bin          string            `json:"bin"`
	Args         []string          `json:"args"`          // placeholders: {prompt} {repo} {model} {permission}
	StreamFormat string            `json:"stream_format"` // jsonl | text
	Env          map[string]string `json:"env"`
	Adapter      string            `json:"adapter"` // auto | headless | pty
}

// Detect decides which transport suits bin. "auto" probes --help for a
// non-interactive mode; anything ambiguous falls back to pty, which always
// works for a TUI but cannot be structured.
func Detect(ctx context.Context, bin string) string {
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cctx, bin, "--help").CombinedOutput()
	if err != nil && len(out) == 0 {
		return "pty"
	}
	helpText := strings.ToLower(string(out))
	if strings.Contains(helpText, "--mode rpc") && strings.Contains(helpText, "--session-id") {
		return "rpc"
	}
	for _, flag := range []string{"--print", "--execute", "-x", "--output-format", "-p,"} {
		if strings.Contains(helpText, flag) {
			return "headless"
		}
	}
	return "pty"
}

// Choose resolves the adapter kind for an agent spec.
func Choose(ctx context.Context, spec Spec) string {
	switch spec.Adapter {
	case "rpc", "headless", "pty":
		return spec.Adapter
	}
	if spec.Bin == "" {
		return "pty"
	}
	return Detect(ctx, spec.Bin)
}

// Interjector is implemented by adapters that accept messages mid-run
// (Pi: steer / follow_up). The UI's "interject" button uses it instead of a
// client-side queue.
type Interjector interface {
	Steer(text string) error
	FollowUp(text string) error
}

// UIController answers extension_ui_request records (Pi RPC).
type UIController interface {
	RespondUI(requestID string, payload map[string]any) error
}

// ModelController switches model / thinking level on a live session.
type ModelController interface {
	SetModel(model string) error
	SetThinking(level string) error
}

func New(kind string, spec Spec) Adapter {
	switch kind {
	case "headless":
		return &Headless{spec: spec}
	case "rpc":
		return NewRPC(spec, "", RPCOptions{})
	default:
		return &Pty{spec: spec}
	}
}

func expand(tmpl string, req Request) string {
	r := strings.NewReplacer(
		"{prompt}", "",
		"{repo}", req.Repo,
		"{model}", req.Model,
		"{permission}", req.Permission,
		"{session}", req.SessionID,
	)
	return r.Replace(tmpl)
}

func baseEnv(req Request) []string {
	env := []string{
		"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
		"HOME=/root", "LANG=C.UTF-8", "TERM=dumb",
		"PIGO_SESSION=" + req.SessionID,
		"PIGO_SESSION_MODEL=" + req.Model,
		"PIGO_SESSION_PERMISSION=" + req.Permission,
		"PIGO_WORKSPACE=" + req.Repo,
	}
	return append(env, req.Env...)
}

// ---------------------------------------------------------------- headless

type Headless struct {
	spec Spec
	mu   sync.Mutex
	cmd  *exec.Cmd
}

func (h *Headless) Kind() string { return "headless" }

// Turn runs one non-interactive turn and streams normalized events.
func (h *Headless) Turn(ctx context.Context, req Request, text string, emit Emit) error {
	if h.spec.Bin == "" {
		return errors.New("headless adapter: agent has no bin")
	}
	args := make([]string, 0, len(h.spec.Args))
	for _, a := range h.spec.Args {
		args = append(args, strings.ReplaceAll(a, "{prompt}", text))
	}
	if len(args) == 0 {
		return errors.New("headless adapter: manifest chat.args is empty")
	}
	for i, a := range args {
		args[i] = expand(a, req)
	}
	cmd := exec.CommandContext(ctx, h.spec.Bin, args...)
	cmd.Dir = req.Repo
	env := baseEnv(req)
	for k, v := range h.spec.Env {
		env = append(env, k+"="+v)
	}
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
	}
	cmd.WaitDelay = 5 * time.Second
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	h.mu.Lock()
	h.cmd = cmd
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		h.cmd = nil
		h.mu.Unlock()
	}()
	if err := cmd.Start(); err != nil {
		return err
	}
	go scanStderr(stderr, emit)
	fmt := h.spec.StreamFormat
	if fmt == "" {
		fmt = "jsonl"
	}
	if err := scanStdout(stdout, fmt, emit); err != nil {
		return err
	}
	err = cmd.Wait()
	if ctx.Err() == context.Canceled {
		emit(Event{Type: "status", State: "interrupted"})
	}
	return err
}

func scanStderr(r io.Reader, emit Emit) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 8<<10), 1<<20)
	for sc.Scan() {
		if line := strings.TrimSpace(sc.Text()); line != "" {
			emit(Event{Type: "log", Text: line})
		}
	}
}

func scanStdout(r io.Reader, format string, emit Emit) error {
	if format == "text" {
		buf := make([]byte, 8<<10)
		for {
			n, err := r.Read(buf)
			if n > 0 {
				emit(Event{Type: "assistant_delta", Text: string(buf[:n])})
			}
			if err != nil {
				if errors.Is(err, io.EOF) {
					return nil
				}
				return err
			}
		}
	}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 16<<10), 1<<20)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		for _, ev := range NormalizeJSON(line) {
			emit(ev)
		}
	}
	return sc.Err()
}

// NormalizeJSON maps one agent JSON line onto our event vocabulary. The target
// agent's schema is unknown (docs/agents.md TODO), so this is deliberately
// tolerant: unknown shapes become raw delta text instead of being dropped.
func NormalizeJSON(line []byte) []Event {
	var m map[string]any
	if err := json.Unmarshal(line, &m); err != nil {
		return []Event{{Type: "assistant_delta", Text: string(line) + "\n"}}
	}
	kind := strings.ToLower(str(m["type"]))
	if kind == "" {
		kind = strings.ToLower(str(m["event"]))
	}
	out := []Event{}
	add := func(e Event) { out = append(out, e) }

	text := firstString(m, "text", "delta", "content", "message")
	switch kind {
	case "tool_use", "tool_call", "function_call":
		add(Event{Type: "tool_call", Tool: firstString(m, "name", "tool", "tool_name"),
			CallID: firstString(m, "id", "call_id"), Input: jsonish(firstValue(m, "input", "arguments", "args")), State: "running"})
	case "tool_result", "function_result":
		ev := Event{Type: "tool_result", CallID: firstString(m, "id", "call_id", "tool_use_id"),
			Output: jsonish(firstValue(m, "output", "content", "result")), State: "ok"}
		if isErr, ok := m["is_error"].(bool); ok && isErr {
			ev.State = "error"
		}
		add(ev)
	case "result", "done", "turn_end":
		add(Event{Type: "turn_end", Text: text})
	case "error":
		add(Event{Type: "error", Text: firstNonEmpty(text, jsonish(m))})
	default:
		if text != "" {
			add(Event{Type: "assistant_delta", Text: text})
			return out
		}
		add(Event{Type: "assistant_delta", Text: string(line) + "\n"})
	}
	return out
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

func firstString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			if s := jsonish(v); s != "" && s != "null" {
				if s == "{}" || s == "[]" {
					continue
				}
				return s
			}
		}
	}
	return ""
}

func firstValue(m map[string]any, keys ...string) any {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			return v
		}
	}
	return nil
}

func jsonish(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case []any:
		parts := make([]string, 0, len(t))
		for _, item := range t {
			parts = append(parts, jsonish(item))
		}
		return strings.Join(parts, "")
	case map[string]any:
		raw, err := json.Marshal(t)
		if err != nil {
			return fmt.Sprint(t)
		}
		return string(raw)
	default:
		raw, err := json.Marshal(t)
		if err != nil {
			return fmt.Sprint(t)
		}
		return string(raw)
	}
}

func firstNonEmpty(a ...string) string {
	for _, s := range a {
		if s != "" {
			return s
		}
	}
	return ""
}

func (h *Headless) Write([]byte) error { return errors.New("headless adapter has no tty input") }

func (h *Headless) Resize(int, int) error { return nil }

func (h *Headless) Interrupt() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.cmd == nil || h.cmd.Process == nil {
		return nil
	}
	return syscall.Kill(-h.cmd.Process.Pid, syscall.SIGINT)
}

func (h *Headless) Close() {}

// --------------------------------------------------------------------- pty

type Pty struct {
	spec Spec

	mu    sync.Mutex
	ptmx  *os.File
	cmd   *exec.Cmd
	alive bool
}

func (p *Pty) Kind() string { return "pty" }

// Turn spawns the agent TUI once per session and then types the prompt into
// it, matching what dsh-go does for TUI-only agents.
func (p *Pty) Turn(ctx context.Context, req Request, prompt string, emit Emit) error {
	if err := p.start(ctx, req, emit); err != nil {
		return err
	}
	if prompt == "" {
		return nil
	}
	return p.writeString(prompt + "\r")
}

func (p *Pty) start(ctx context.Context, req Request, emit Emit) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.alive {
		return nil
	}
	if p.spec.Bin == "" {
		return errors.New("pty adapter: agent has no bin")
	}
	args := make([]string, 0, len(p.spec.Args))
	for _, a := range p.spec.Args {
		if strings.Contains(a, "{prompt}") {
			continue // prompt is typed via Send
		}
		args = append(args, expand(a, req))
	}
	if _, err := os.Stat(p.spec.Bin); err != nil {
		return fmt.Errorf("pty adapter: %s not installed", p.spec.Bin)
	}
	cmd := exec.CommandContext(ctx, p.spec.Bin, args...)
	cmd.Dir = req.Repo
	env := baseEnv(req)
	env = append(env, "TERM=xterm-256color")
	for k, v := range p.spec.Env {
		env = append(env, k+"="+v)
	}
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: 100, Rows: 30})
	if err != nil {
		return err
	}
	p.ptmx, p.cmd, p.alive = ptmx, cmd, true
	go func(f *os.File) {
		buf := make([]byte, 32<<10)
		for {
			n, err := f.Read(buf)
			if n > 0 {
				emit(Event{Type: "pty_data", Data: base64.StdEncoding.EncodeToString(buf[:n])})
			}
			if err != nil {
				break
			}
		}
		p.mu.Lock()
		p.alive = false
		p.mu.Unlock()
		emit(Event{Type: "status", State: "exited"})
	}(ptmx)
	return nil
}

func (p *Pty) writeString(s string) error {
	p.mu.Lock()
	ptmx := p.ptmx
	p.mu.Unlock()
	if ptmx == nil {
		return errors.New("pty adapter not running")
	}
	_, err := ptmx.Write([]byte(s))
	return err
}

func (p *Pty) Write(b []byte) error {
	p.mu.Lock()
	ptmx := p.ptmx
	p.mu.Unlock()
	if ptmx == nil {
		return errors.New("pty adapter not running")
	}
	_, err := ptmx.Write(b)
	return err
}

func (p *Pty) Resize(cols, rows int) error {
	p.mu.Lock()
	ptmx := p.ptmx
	p.mu.Unlock()
	if ptmx == nil || cols <= 0 || rows <= 0 {
		return nil
	}
	return pty.Setsize(ptmx, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)})
}

func (p *Pty) Interrupt() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ptmx == nil {
		return nil
	}
	_, err := p.ptmx.Write([]byte{0x03})
	return err
}

func (p *Pty) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ptmx != nil {
		p.ptmx.Close()
		p.ptmx = nil
	}
	if p.cmd != nil && p.cmd.Process != nil {
		_ = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGTERM)
	}
	p.alive = false
}
