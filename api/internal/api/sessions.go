package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/websocket"

	"github.com/pi-go/pi-go/api/internal/adapter"
	"github.com/pi-go/pi-go/api/internal/plugin"
)

// ---- agents ---------------------------------------------------------------

type agentView struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Bin         string `json:"bin"`
	Adapter     string `json:"adapter"`
	Configured  bool   `json:"chat_configured"`
	Installed   bool   `json:"installed"`
}

func (s *Server) handleAgents(w http.ResponseWriter, r *http.Request) {
	infos := s.mgr.AgentInfos()
	out := make([]agentView, 0, len(infos))
	for _, a := range infos {
		kind := a.Adapter
		if kind == "auto" {
			kind = s.resolveAdapter(a.Name)
		}
		out = append(out, agentView{
			Name: a.Name, Description: a.Description, Bin: a.Bin,
			Adapter: kind, Configured: a.Configured, Installed: a.Installed,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"agents": out})
}

// resolveAdapter caches the runtime probe: `--help` is not free on a phone.
func (s *Server) resolveAdapter(name string) string {
	s.adMu.Lock()
	defer s.adMu.Unlock()
	if kind, ok := s.adapters[name]; ok {
		return kind
	}
	spec, ok := s.mgr.ChatSpec(name)
	if !ok {
		return "pty"
	}
	kind := adapter.Choose(context.Background(), spec)
	s.adapters[name] = kind
	return kind
}

// ---- sessions -------------------------------------------------------------

type createSessionReq struct {
	Name       string `json:"name"`
	Agent      string `json:"agent"`
	Model      string `json:"model"`
	Permission string `json:"permission"`
}

func (s *Server) handleListSessions(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"sessions": s.sess.List()})
}

func (s *Server) handleCreateSession(w http.ResponseWriter, r *http.Request) {
	if !s.authorized(w, r) {
		return
	}
	var req createSessionReq
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<10)).Decode(&req); err != nil {
		fail(w, http.StatusBadRequest, "bad_json", err.Error())
		return
	}
	if req.Agent == "" {
		req.Agent = "amp"
	}
	// Cache the probe result before the first turn so the UI knows which
	// renderer (message flow vs embedded terminal) to use.
	s.resolveAdapter(req.Agent)
	meta, err := s.sess.Create(req.Name, req.Agent, req.Model, req.Permission)
	if err != nil {
		fail(w, http.StatusBadRequest, "create_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, meta)
}

func (s *Server) handleGetSession(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	meta, ok := s.sess.Get(id)
	if !ok {
		fail(w, http.StatusNotFound, "unknown_session", "no session "+id)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"session": meta,
		"events":  s.sess.Events(id),
	})
}

type updateSessionReq struct {
	Model      string `json:"model"`
	Permission string `json:"permission"`
}

func (s *Server) handleUpdateSession(w http.ResponseWriter, r *http.Request) {
	if !s.authorized(w, r) {
		return
	}
	var req updateSessionReq
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<10)).Decode(&req); err != nil {
		fail(w, http.StatusBadRequest, "bad_json", err.Error())
		return
	}
	meta, err := s.sess.Update(r.PathValue("id"), req.Model, req.Permission)
	if err != nil {
		fail(w, http.StatusBadRequest, "update_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, meta)
}

type messageReq struct {
	Text string `json:"text"`
	Mode string `json:"mode"` // "" = prompt, "steer", "follow_up"
}

func (s *Server) handleMessage(w http.ResponseWriter, r *http.Request) {
	if !s.authorized(w, r) {
		return
	}
	var req messageReq
	if err := json.NewDecoder(io.LimitReader(r.Body, 256<<10)).Decode(&req); err != nil {
		fail(w, http.StatusBadRequest, "bad_json", err.Error())
		return
	}
	if strings.TrimSpace(req.Text) == "" {
		fail(w, http.StatusBadRequest, "empty_message", "text is required")
		return
	}
	if err := s.sess.Send(r.PathValue("id"), req.Text, req.Mode); err != nil {
		fail(w, http.StatusConflict, "turn_rejected", err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"ok": true})
}

func (s *Server) handleInterrupt(w http.ResponseWriter, r *http.Request) {
	if !s.authorized(w, r) {
		return
	}
	if err := s.sess.Interrupt(r.PathValue("id")); err != nil {
		fail(w, http.StatusBadRequest, "interrupt_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

type inputReq struct {
	Text string `json:"text"`
	B64  string `json:"b64"`
	Cols int    `json:"cols"`
	Rows int    `json:"rows"`
}

func (s *Server) handleInput(w http.ResponseWriter, r *http.Request) {
	if !s.authorized(w, r) {
		return
	}
	var req inputReq
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil {
		fail(w, http.StatusBadRequest, "bad_json", err.Error())
		return
	}
	id := r.PathValue("id")
	if req.Cols > 0 || req.Rows > 0 {
		_ = s.sess.Resize(id, req.Cols, req.Rows)
	}
	if req.Text == "" && req.B64 == "" {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	payload := []byte(req.Text)
	if req.B64 != "" {
		decoded, err := base64.StdEncoding.DecodeString(req.B64)
		if err != nil {
			fail(w, http.StatusBadRequest, "bad_base64", err.Error())
			return
		}
		payload = decoded
	}
	if err := s.sess.Write(id, payload); err != nil {
		fail(w, http.StatusBadRequest, "input_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleSessionEvents streams normalized adapter events. Works for both
// transports: headless sends deltas/tool calls, pty sends base64 pty_data.
func (s *Server) handleSessionEvents(w http.ResponseWriter, r *http.Request) {
	if !s.authorized(w, r) {
		return
	}
	id := r.PathValue("id")
	if _, ok := s.sess.Get(id); !ok {
		fail(w, http.StatusNotFound, "unknown_session", "no session "+id)
		return
	}
	since, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
	replay, ch, unsub := s.sess.Subscribe(id, since)
	defer unsub()

	conn, err := s.ws.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	go func() {
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				cancel()
				return
			}
		}
	}()
	for _, ev := range replay {
		_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		if err := conn.WriteJSON(ev); err != nil {
			return
		}
	}
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-ch:
			if !ok {
				return
			}
			_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if err := conn.WriteJSON(ev); err != nil {
				return
			}
		}
	}
}

// ---- plugins --------------------------------------------------------------

func (s *Server) handlePlugins(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"plugins": s.plug.List()})
}

type pluginActionReq struct {
	Action string `json:"action"`
	Source string `json:"source"`
}

// handlePluginAction covers the three plugin operations Pi-go supports:
// install, update, enable/disable. There is no marketplace backend.
func (s *Server) handlePluginAction(w http.ResponseWriter, r *http.Request) {
	if !s.authorized(w, r) {
		return
	}
	var req pluginActionReq
	if err := json.NewDecoder(io.LimitReader(r.Body, 8<<10)).Decode(&req); err != nil {
		fail(w, http.StatusBadRequest, "bad_json", err.Error())
		return
	}
	if strings.TrimSpace(req.Source) == "" && req.Action != "update" {
		fail(w, http.StatusBadRequest, "bad_request", "source is required")
		return
	}
	var res plugin.Result
	switch req.Action {
	case "install":
		res = s.plug.Install(req.Source)
	case "update":
		res = s.plug.Update(req.Source)
	case "enable":
		res = s.plug.SetEnabled(req.Source, true)
	case "disable":
		res = s.plug.SetEnabled(req.Source, false)
	default:
		fail(w, http.StatusBadRequest, "bad_action", "action must be install, update, enable or disable")
		return
	}
	if !res.OK {
		writeJSON(w, http.StatusBadGateway, res)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// ---- resize / model / queue / extension UI --------------------------------

type resizeReq struct {
	Cols int `json:"cols"`
	Rows int `json:"rows"`
}

func (s *Server) handleResize(w http.ResponseWriter, r *http.Request) {
	if !s.authorized(w, r) {
		return
	}
	var req resizeReq
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<10)).Decode(&req); err != nil {
		fail(w, http.StatusBadRequest, "bad_json", err.Error())
		return
	}
	if err := s.sess.Resize(r.PathValue("id"), req.Cols, req.Rows); err != nil {
		fail(w, http.StatusBadRequest, "resize_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

type modelReq struct {
	Model    string `json:"model"`
	Thinking string `json:"thinking"`
}

func (s *Server) handleSetModel(w http.ResponseWriter, r *http.Request) {
	if !s.authorized(w, r) {
		return
	}
	var req modelReq
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<10)).Decode(&req); err != nil {
		fail(w, http.StatusBadRequest, "bad_json", err.Error())
		return
	}
	id := r.PathValue("id")
	if req.Model != "" {
		if err := s.sess.SetModel(id, req.Model); err != nil {
			fail(w, http.StatusBadGateway, "set_model_failed", err.Error())
			return
		}
	}
	if req.Thinking != "" {
		if err := s.sess.SetThinking(id, req.Thinking); err != nil {
			fail(w, http.StatusBadGateway, "set_thinking_failed", err.Error())
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleClearQueue(w http.ResponseWriter, r *http.Request) {
	if !s.authorized(w, r) {
		return
	}
	data, err := s.sess.ClearQueue(r.PathValue("id"))
	if err != nil {
		fail(w, http.StatusBadGateway, "clear_queue_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "queue": data})
}

// handleUI answers an extension_ui_request. Dialogs in Pi block until we
// reply, so this endpoint is what makes extensions usable from the phone.
func (s *Server) handleUI(w http.ResponseWriter, r *http.Request) {
	if !s.authorized(w, r) {
		return
	}
	var body map[string]any
	if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&body); err != nil {
		fail(w, http.StatusBadRequest, "bad_json", err.Error())
		return
	}
	requestID, _ := body["id"].(string)
	if requestID == "" {
		fail(w, http.StatusBadRequest, "bad_request", "ui response needs the request id")
		return
	}
	delete(body, "id")
	if err := s.sess.RespondUI(r.PathValue("id"), requestID, body); err != nil {
		fail(w, http.StatusBadGateway, "ui_response_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// ---- agent readiness / login ---------------------------------------------

// handleAgentAuth runs the agent's own readiness probe. For Pi this is
// `pi auth check --json`, which needs a provider or model to resolve.
func (s *Server) handleAgentAuth(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	spec, ok := s.mgr.ChatSpec(name)
	if !ok {
		fail(w, http.StatusNotFound, "unknown_agent", "no agent "+name)
		return
	}
	args := []string{"auth", "check", "--json"}
	if p := r.URL.Query().Get("provider"); p != "" {
		args = append(args, "--provider", p)
	}
	if m := r.URL.Query().Get("model"); m != "" {
		args = append(args, "--model", m)
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, spec.Bin, args...)
	out, err := cmd.CombinedOutput()
	ready := err == nil
	writeJSON(w, http.StatusOK, map[string]any{
		"agent": name, "ready": ready, "output": string(out),
		"error": errString(err),
	})
}

type loginReq struct {
	Provider string `json:"provider"`
	APIKey   string `json:"api_key"`
}

// handleAgentLogin stores a provider API key through the agent's own CLI.
// The key crosses loopback HTTP only; it is never written to Pi-go state.
func (s *Server) handleAgentLogin(w http.ResponseWriter, r *http.Request) {
	if !s.authorized(w, r) {
		return
	}
	name := r.PathValue("name")
	spec, ok := s.mgr.ChatSpec(name)
	if !ok {
		fail(w, http.StatusNotFound, "unknown_agent", "no agent "+name)
		return
	}
	var req loginReq
	if err := json.NewDecoder(io.LimitReader(r.Body, 8<<10)).Decode(&req); err != nil {
		fail(w, http.StatusBadRequest, "bad_json", err.Error())
		return
	}
	if req.Provider == "" || req.APIKey == "" {
		fail(w, http.StatusBadRequest, "bad_request", "provider and api_key are required")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, spec.Bin, "auth", "login", req.Provider, "--api-key", req.APIKey)
	out, err := cmd.CombinedOutput()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": err == nil, "output": string(out), "error": errString(err),
	})
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

var _ = websocket.CloseNormalClosure
