package adapter

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// RPC drives Pi's `--mode rpc` protocol: one long-lived child per session,
// JSONL commands on stdin, JSONL responses and session events on stdout.
//
// Framing rules that matter here:
//   - records split on LF only (never U+2028/U+2029), so bufio.Reader.ReadBytes
//     is used instead of any Unicode-aware line reader;
//   - stdout carries protocol records only, diagnostics go to stderr;
//   - the reader is attached before the first prompt so a fast run cannot
//     slip past us.
type RPC struct {
	spec     Spec
	session  string
	options  RPCOptions
	mu       sync.Mutex
	cmd      *exec.Cmd
	stdin    io.WriteCloser
	alive    bool
	emit     Emit
	pending  map[string]chan rpcResponse
	nextID   atomic.Int64
	stderr   *ringBuffer
	startErr error
}

type RPCOptions struct {
	SessionDir string
	AgentDir   string
	Permission string
	Model      string
	Thinking   string
}

type rpcResponse struct {
	ID      string          `json:"id"`
	Type    string          `json:"type"`
	Command string          `json:"command"`
	Success bool            `json:"success"`
	Error   string          `json:"error"`
	Data    json.RawMessage `json:"data"`
}

func NewRPC(spec Spec, sessionID string, opts RPCOptions) *RPC {
	return &RPC{
		spec:    spec,
		session: sessionID,
		options: opts,
		pending: map[string]chan rpcResponse{},
		stderr:  newRingBuffer(64 << 10),
	}
}

func (p *RPC) Kind() string { return "rpc" }

// toolsArgs maps the session permission tier onto Pi's tool allowlist. Pi has
// no permission system of its own: this narrows the tool surface, the sandbox
// is still the real boundary (docs/isolation.md).
func toolsArgs(permission string) []string {
	switch permission {
	case "readonly":
		return []string{"--tools", "read,grep,find,ls"}
	case "full":
		return []string{"--tools", "+codemode"}
	default: // workspace
		return nil
	}
}

func (p *RPC) Start(ctx context.Context, req Request, emit Emit) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.alive {
		p.emit = emit
		return nil
	}
	if p.spec.Bin == "" {
		return errors.New("rpc adapter: agent has no bin")
	}
	if _, err := os.Stat(p.spec.Bin); err != nil {
		return fmt.Errorf("rpc adapter: %s not installed (run the Pi install step)", p.spec.Bin)
	}
	if p.options.SessionDir != "" {
		_ = os.MkdirAll(p.options.SessionDir, 0o750)
	}
	if p.options.AgentDir != "" {
		_ = os.MkdirAll(p.options.AgentDir, 0o750)
	}
	args := []string{"--mode", "rpc", "--session-id", p.session}
	if p.options.SessionDir != "" {
		args = append(args, "--session-dir", p.options.SessionDir)
	}
	if p.options.AgentDir != "" {
		args = append(args, "--agent-dir", p.options.AgentDir)
	}
	args = append(args, toolsArgs(p.options.Permission)...)

	cmd := exec.CommandContext(ctx, p.spec.Bin, args...)
	cmd.Dir = req.Repo
	env := baseEnv(req)
	for k, v := range p.spec.Env {
		env = append(env, k+"="+v)
	}
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start %s: %w", p.spec.Bin, err)
	}
	p.cmd, p.stdin, p.alive, p.emit = cmd, stdin, true, emit
	p.stderr.Reset()

	go p.readStdout(stdout)
	go p.readStderr(stderr, emit)

	if p.options.Model != "" {
		go p.applyModel(p.options.Model)
	}
	return nil
}

func (p *RPC) applyModel(model string) {
	provider, id, ok := strings.Cut(model, "/")
	if !ok || provider == "" || id == "" {
		return
	}
	if _, err := p.call(10*time.Second, map[string]any{
		"type": "set_model", "provider": provider, "modelId": id,
	}); err != nil {
		p.emitEvent(Event{Type: "log", Text: "set_model failed: " + err.Error()})
	}
}

func (p *RPC) readStdout(r io.Reader) {
	br := bufio.NewReaderSize(r, 64<<10)
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			line = bytes.TrimRight(line, "\r\n")
			if len(line) > 0 && len(line) < 16<<20 {
				p.handleLine(line)
			}
		}
		if err != nil {
			break
		}
	}
	p.mu.Lock()
	p.alive = false
	p.mu.Unlock()
	p.failPending(errors.New("pi rpc process exited: " + p.stderr.Tail(600)))
	p.emitEvent(Event{Type: "status", State: "exited"})
}

func (p *RPC) readStderr(r io.Reader, emit Emit) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 8<<10), 256<<10)
	for sc.Scan() {
		line := sc.Text()
		p.stderr.WriteString(line + "\n")
		if len(line) > 400 {
			line = line[:400]
		}
		if trimmed := strings.TrimSpace(line); trimmed != "" && emit != nil {
			emit(Event{Type: "log", Text: trimmed})
		}
	}
}

func (p *RPC) handleLine(line []byte) {
	var probe struct {
		Type    string `json:"type"`
		ID      string `json:"id"`
		Command string `json:"command"`
		Success bool   `json:"success"`
	}
	if err := json.Unmarshal(line, &probe); err != nil {
		return
	}
	if probe.Type == "response" {
		p.mu.Lock()
		ch, ok := p.pending[probe.ID]
		delete(p.pending, probe.ID)
		p.mu.Unlock()
		if ok {
			var resp rpcResponse
			_ = json.Unmarshal(line, &resp)
			select {
			case ch <- resp:
			default:
			}
		}
		return
	}
	for _, ev := range mapPiEvent(line) {
		p.emitEvent(ev)
	}
}

func (p *RPC) emitEvent(ev Event) {
	p.mu.Lock()
	emit := p.emit
	p.mu.Unlock()
	if emit != nil {
		emit(ev)
	}
}

func (p *RPC) call(timeout time.Duration, cmd map[string]any) (rpcResponse, error) {
	id := fmt.Sprintf("pigo-%d", p.nextID.Add(1))
	cmd["id"] = id
	ch := make(chan rpcResponse, 1)
	p.mu.Lock()
	stdin := p.stdin
	if stdin == nil || !p.alive {
		p.mu.Unlock()
		return rpcResponse{}, errors.New("pi rpc not running")
	}
	p.pending[id] = ch
	p.mu.Unlock()
	raw, err := json.Marshal(cmd)
	if err != nil {
		return rpcResponse{}, err
	}
	raw = append(raw, '\n')
	p.mu.Lock()
	_, err = stdin.Write(raw)
	p.mu.Unlock()
	if err != nil {
		return rpcResponse{}, err
	}
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	select {
	case resp := <-ch:
		if !resp.Success {
			return resp, errors.New(firstNonEmpty(resp.Error, "command failed: "+resp.Command))
		}
		return resp, nil
	case <-time.After(timeout):
		p.mu.Lock()
		delete(p.pending, id)
		p.mu.Unlock()
		return rpcResponse{}, fmt.Errorf("no response to %v within %s", cmd["type"], timeout)
	}
}

func (p *RPC) failPending(err error) {
	p.mu.Lock()
	pending := p.pending
	p.pending = map[string]chan rpcResponse{}
	p.mu.Unlock()
	for _, ch := range pending {
		select {
		case ch <- rpcResponse{Type: "response", Success: false, Error: err.Error()}:
		default:
		}
	}
}

func (p *RPC) Turn(ctx context.Context, req Request, prompt string, emit Emit) error {
	if err := p.Start(ctx, req, emit); err != nil {
		return err
	}
	// The event reader was attached in Start(), before this prompt exists, so
	// a run that finishes immediately still lands in the stream.
	cmd := map[string]any{"type": "prompt", "message": prompt}
	if resp, err := p.call(30*time.Second, cmd); err != nil {
		if p.alive && strings.Contains(strings.ToLower(err.Error()), "stream") {
			if _, serr := p.call(10*time.Second, map[string]any{"type": "steer", "message": prompt}); serr == nil {
				return nil
			}
		}
		_ = resp
		return err
	}
	return nil
}

func (p *RPC) Steer(text string) error {
	_, err := p.call(10*time.Second, map[string]any{"type": "steer", "message": text})
	return err
}

func (p *RPC) FollowUp(text string) error {
	_, err := p.call(10*time.Second, map[string]any{"type": "follow_up", "message": text})
	return err
}

func (p *RPC) ClearQueue() (string, error) {
	resp, err := p.call(10*time.Second, map[string]any{"type": "clear_queue"})
	if err != nil {
		return "", err
	}
	return string(resp.Data), nil
}

func (p *RPC) Interrupt() error {
	_, err := p.call(60*time.Second, map[string]any{"type": "abort"})
	return err
}

func (p *RPC) RespondUI(id string, payload map[string]any) error {
	body := map[string]any{"type": "extension_ui_response", "id": id}
	for k, v := range payload {
		body[k] = v
	}
	return p.writeRaw(body)
}

func (p *RPC) SetModel(model string) error {
	provider, id, ok := strings.Cut(model, "/")
	if !ok {
		return errors.New("model must be provider/id")
	}
	_, err := p.call(15*time.Second, map[string]any{"type": "set_model", "provider": provider, "modelId": id})
	return err
}

func (p *RPC) SetThinking(level string) error {
	_, err := p.call(10*time.Second, map[string]any{"type": "set_thinking_level", "level": level})
	return err
}

func (p *RPC) AvailableModels() (json.RawMessage, error) {
	resp, err := p.call(20*time.Second, map[string]any{"type": "get_available_models"})
	if err != nil {
		return nil, err
	}
	return resp.Data, nil
}

func (p *RPC) State() (json.RawMessage, error) {
	resp, err := p.call(10*time.Second, map[string]any{"type": "get_state"})
	if err != nil {
		return nil, err
	}
	return resp.Data, nil
}

func (p *RPC) writeRaw(cmd map[string]any) error {
	raw, err := json.Marshal(cmd)
	if err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stdin == nil || !p.alive {
		return errors.New("pi rpc not running")
	}
	_, err = p.stdin.Write(append(raw, '\n'))
	return err
}

func (p *RPC) Write([]byte) error {
	return errors.New("rpc adapter does not take raw tty input; use steer")
}

func (p *RPC) Resize(int, int) error { return nil }

func (p *RPC) Close() {
	p.mu.Lock()
	stdin := p.stdin
	cmd := p.cmd
	p.stdin = nil
	p.alive = false
	p.mu.Unlock()
	if stdin != nil {
		// Closing stdin is Pi's orderly shutdown signal.
		_ = stdin.Close()
	}
	if cmd != nil && cmd.Process != nil {
		go func() {
			done := make(chan struct{})
			go func() { _ = cmd.Wait(); close(done) }()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
			}
		}()
	}
}

// mapPiEvent translates Pi session events into Pi-go chat events. Shapes are
// from docs/json.md of the installed Pi version; unknown events are dropped
// except for errors, which are surfaced.
func mapPiEvent(line []byte) []Event {
	var m map[string]any
	if err := json.Unmarshal(line, &m); err != nil {
		return nil
	}
	kind := str(m["type"])
	out := []Event{}
	add := func(e Event) { out = append(out, e) }
	switch kind {
	case "agent_start":
		add(Event{Type: "status", State: "running"})
	case "agent_settled":
		add(Event{Type: "turn_end"})
		add(Event{Type: "status", State: "idle"})
	case "message_update":
		ame, _ := m["assistantMessageEvent"].(map[string]any)
		if ame == nil {
			return nil
		}
		switch str(ame["type"]) {
		case "text_delta":
			add(Event{Type: "assistant_delta", Text: str(ame["delta"])})
		case "toolcall_end":
			tc, _ := ame["toolCall"].(map[string]any)
			add(Event{Type: "tool_call", Tool: str(tc["name"]), CallID: str(tc["id"]),
				Input: jsonish(tc["arguments"]), State: "running"})
		}
	case "message_end":
		msg, _ := m["message"].(map[string]any)
		if msg == nil {
			return nil
		}
		if str(msg["role"]) == "assistant" {
			if text := contentText(msg["content"]); text != "" {
				add(Event{Type: "assistant_message", Text: text})
			}
		}
	case "tool_execution_start":
		add(Event{Type: "tool_call", Tool: str(m["toolName"]), CallID: str(m["toolCallId"]),
			Input: jsonish(m["args"]), State: "running"})
	case "tool_execution_update":
		add(Event{Type: "tool_result", CallID: str(m["toolCallId"]),
			Output: contentText(m["partialResult"]), State: "running"})
	case "tool_execution_end":
		state := "ok"
		if isErr, ok := m["isError"].(bool); ok && isErr {
			state = "error"
		}
		add(Event{Type: "tool_result", CallID: str(m["toolCallId"]),
			Output: contentText(m["result"]), State: state})
	case "bash_execution_update":
		add(Event{Type: "tool_result", CallID: str(m["id"]), Output: contentText(m),
			State: "running", Tool: "bash"})
	case "queue_update":
		add(Event{Type: "queue", Text: jsonish(map[string]any{
			"steering": m["steering"], "followUp": m["followUp"]})})
	case "extension_ui_request":
		add(Event{Type: "ui_request", CallID: str(m["id"]), Text: str(m["method"]), Input: string(line)})
	case "error":
		add(Event{Type: "error", Text: firstNonEmpty(str(m["error"]), str(m["message"]))})
	case "auto_retry_start":
		add(Event{Type: "retry", Text: fmt.Sprintf("retry %v/%v: %v", m["attempt"], m["maxAttempts"], m["errorMessage"])})
	case "auto_retry_end":
		if ok, _ := m["success"].(bool); !ok {
			add(Event{Type: "error", Text: firstNonEmpty(str(m["finalError"]), "retries exhausted")})
		}
	case "compaction_start":
		add(Event{Type: "compaction", State: "running", Text: str(m["reason"])})
	case "compaction_end":
		add(Event{Type: "compaction", State: "done"})
	case "session_info_changed":
		add(Event{Type: "meta", Text: "session:" + str(m["name"])})
	}
	return out
}

// contentText flattens Pi content blocks (string or [{type,text}]) to text.
func contentText(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case []any:
		var b strings.Builder
		for _, item := range t {
			if m, ok := item.(map[string]any); ok {
				if txt, ok := m["text"].(string); ok {
					b.WriteString(txt)
					b.WriteString("\n")
				}
				continue
			}
			b.WriteString(jsonish(item))
		}
		return strings.TrimRight(b.String(), "\n")
	case map[string]any:
		if c, ok := t["content"]; ok {
			return contentText(c)
		}
		if s, ok := t["text"].(string); ok {
			return s
		}
		return jsonish(t)
	}
	return jsonish(v)
}

// ringBuffer keeps the tail of stderr for error messages without unbounded
// growth in a long-lived process.
type ringBuffer struct {
	mu  sync.Mutex
	buf []byte
	max int
}

func newRingBuffer(max int) *ringBuffer { return &ringBuffer{max: max} }

func (r *ringBuffer) WriteString(s string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.buf = append(r.buf, s...)
	if len(r.buf) > r.max {
		r.buf = r.buf[len(r.buf)-r.max:]
	}
}

func (r *ringBuffer) Tail(n int) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.buf) <= n {
		return string(r.buf)
	}
	return string(r.buf[len(r.buf)-n:])
}

func (r *ringBuffer) Reset() {
	r.mu.Lock()
	r.buf = nil
	r.mu.Unlock()
}
