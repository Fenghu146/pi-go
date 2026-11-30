// Package api serves the control plane: status, unit control, logs, exec and
// the tmux-backed terminal socket. Reads are open on loopback; every write
// needs the local token the host writes into the sandbox.
package api

import (
	"crypto/subtle"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/pi-go/pi-go/api/internal/agent"
	"github.com/pi-go/pi-go/api/internal/config"
	"github.com/pi-go/pi-go/api/internal/pathguard"
	"github.com/pi-go/pi-go/api/internal/plugin"
	"github.com/pi-go/pi-go/api/internal/session"
	"github.com/pi-go/pi-go/api/internal/state"
	"github.com/pi-go/pi-go/api/internal/sysinfo"
	"github.com/pi-go/pi-go/api/internal/term"
	"github.com/pi-go/pi-go/api/internal/webui"
)

type Server struct {
	cfg    config.Config
	mgr    *agent.Manager
	store  *state.Store
	layers *state.Layers
	sess   *session.Manager
	plug   *plugin.Manager
	start  time.Time
	ws     websocket.Upgrader

	adMu     sync.Mutex
	adapters map[string]string
}

func New(cfg config.Config, mgr *agent.Manager, store *state.Store, layers *state.Layers, sess *session.Manager, plug *plugin.Manager) *Server {
	s := &Server{cfg: cfg, mgr: mgr, store: store, layers: layers, sess: sess, plug: plug,
		start: time.Now(), adapters: map[string]string{}}
	s.ws = websocket.Upgrader{
		ReadBufferSize:  16 << 10,
		WriteBufferSize: 16 << 10,
		CheckOrigin:     sameOrigin,
	}
	return s
}

// sameOrigin blocks DNS-rebinding from arbitrary web pages while allowing the
// WebView asset origin and native clients (no Origin header).
func sameOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" || origin == "null" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	host := u.Hostname()
	return host == "127.0.0.1" || host == "localhost" || host == "appassets.androidplatform.net"
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", s.handleHealth)
	mux.HandleFunc("GET /api/status", s.handleStatus)
	mux.HandleFunc("GET /api/logs", s.handleLogs)
	mux.HandleFunc("POST /api/services/{name}/{action}", s.handleService)
	mux.HandleFunc("POST /api/exec", s.handleExec)
	mux.HandleFunc("GET /api/term", s.handleTerm)
	mux.HandleFunc("GET /api/agents", s.handleAgents)
	mux.HandleFunc("GET /api/agents/{name}/auth", s.handleAgentAuth)
	mux.HandleFunc("POST /api/agents/{name}/login", s.handleAgentLogin)
	mux.HandleFunc("GET /api/sessions", s.handleListSessions)
	mux.HandleFunc("POST /api/sessions", s.handleCreateSession)
	mux.HandleFunc("GET /api/sessions/{id}", s.handleGetSession)
	mux.HandleFunc("POST /api/sessions/{id}", s.handleUpdateSession)
	mux.HandleFunc("POST /api/sessions/{id}/messages", s.handleMessage)
	mux.HandleFunc("POST /api/sessions/{id}/interrupt", s.handleInterrupt)
	mux.HandleFunc("POST /api/sessions/{id}/input", s.handleInput)
	mux.HandleFunc("POST /api/sessions/{id}/resize", s.handleResize)
	mux.HandleFunc("POST /api/sessions/{id}/model", s.handleSetModel)
	mux.HandleFunc("POST /api/sessions/{id}/queue/clear", s.handleClearQueue)
	mux.HandleFunc("POST /api/sessions/{id}/ui", s.handleUI)
	mux.HandleFunc("GET /api/sessions/{id}/events", s.handleSessionEvents)
	mux.HandleFunc("GET /api/plugins", s.handlePlugins)
	mux.HandleFunc("POST /api/plugins/action", s.handlePluginAction)
	ui := webui.Handler()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			fail(w, http.StatusNotFound, "not_found", "no route "+r.Method+" "+r.URL.Path)
			return
		}
		ui.ServeHTTP(w, r)
	})
	return logRequests(mux)
}

func logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"version":    config.Version,
		"uptime_sec": int(time.Since(s.start).Seconds()),
	})
}

type versions struct {
	Control string `json:"control"`
	Rootfs  string `json:"rootfs"`
	APK     string `json:"apk"`
	Amp     string `json:"amp"`
}

type memoryGate struct {
	AvailableMB   int  `json:"available_mb"`
	ReserveMB     int  `json:"reserve_mb"`
	MaxModelMemMB int  `json:"max_model_mem_mb"`
	OneBModelFits bool `json:"one_b_model_fits"`
}

type statusResponse struct {
	Now       string            `json:"now"`
	Versions  versions          `json:"versions"`
	System    sysinfo.System    `json:"system"`
	Boot      state.Data        `json:"boot"`
	Policy    string            `json:"policy"`
	Sessions  int               `json:"sessions"`
	Binds     int               `json:"bind_count"`
	Layers    map[string]string `json:"layers"`
	Services  []agent.Snapshot  `json:"services"`
	Memory    memoryGate        `json:"memory_gate"`
	LogCapMB  int               `json:"log_cap_mb"`
	LogUsedKB int64             `json:"log_used_kb"`
	Workspace string            `json:"workspace"`
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	sys := sysinfo.Read(s.cfg.Workspace)
	sd := s.store.Snapshot()
	reserve := 512
	maxModel := sys.MemAvailableMB - reserve
	if maxModel < 0 {
		maxModel = 0
	}
	binds, _ := strconv.Atoi(os.Getenv("PIGO_BIND_COUNT"))
	writeJSON(w, http.StatusOK, statusResponse{
		Now: time.Now().UTC().Format(time.RFC3339),
		Versions: versions{
			Control: config.Version,
			Rootfs:  sysinfo.VersionFile(s.cfg.PigoRoot + "/VERSION"),
			APK:     s.cfg.APKVersion,
			Amp:     sd.AmpVersion,
		},
		System:   sys,
		Boot:     sd,
		Policy:   s.cfg.Policy,
		Sessions: s.mgr.Sessions(),
		Binds:    binds,
		Layers:   s.layers.Get(),
		Services: s.mgr.Snapshots(),
		Memory: memoryGate{
			AvailableMB:   sys.MemAvailableMB,
			ReserveMB:     reserve,
			MaxModelMemMB: maxModel,
			OneBModelFits: maxModel >= 1400,
		},
		LogCapMB:  int(s.cfg.LogCapByte >> 20),
		LogUsedKB: dirSizeKB(s.cfg.LogDir),
		Workspace: s.cfg.Workspace,
	})
}

func (s *Server) handleLogs(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if name == "" {
		fail(w, http.StatusBadRequest, "bad_request", "name is required")
		return
	}
	tail, _ := strconv.Atoi(r.URL.Query().Get("tail"))
	lines, err := s.mgr.Tail(name, tail)
	if err != nil {
		fail(w, http.StatusNotFound, "unknown_unit", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"name": name, "lines": lines})
}

func (s *Server) handleService(w http.ResponseWriter, r *http.Request) {
	if !s.authorized(w, r) {
		return
	}
	name := r.PathValue("name")
	action := r.PathValue("action")
	var err error
	switch action {
	case "start":
		err = s.mgr.Start(name)
	case "stop":
		err = s.mgr.StopUnit(name)
	case "restart":
		err = s.mgr.Restart(name)
	default:
		fail(w, http.StatusBadRequest, "bad_action", "action must be start, stop or restart")
		return
	}
	if err != nil {
		fail(w, http.StatusBadRequest, "unit_error", err.Error())
		return
	}
	snap, _ := s.mgr.Get(name)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "service": snap})
}

type execRequest struct {
	Cmd       string `json:"cmd"`
	Cwd       string `json:"cwd"`
	TimeoutMs int    `json:"timeout_ms"`
}

func (s *Server) handleExec(w http.ResponseWriter, r *http.Request) {
	if !s.authorized(w, r) {
		return
	}
	var req execRequest
	body := io.LimitReader(r.Body, 8<<10)
	if err := json.NewDecoder(body).Decode(&req); err != nil {
		fail(w, http.StatusBadRequest, "bad_json", err.Error())
		return
	}
	if strings.TrimSpace(req.Cmd) == "" {
		fail(w, http.StatusBadRequest, "bad_request", "cmd is required")
		return
	}
	cwd := req.Cwd
	if cwd == "" {
		cwd = s.cfg.Workspace
	}
	resolved, err := pathguard.Resolve(cwd, s.cfg.Workspace)
	if err != nil {
		fail(w, http.StatusBadRequest, "path_rejected", err.Error())
		return
	}
	timeout := time.Duration(req.TimeoutMs) * time.Millisecond
	if timeout <= 0 || timeout > 10*time.Minute {
		timeout = 30 * time.Second
	}
	s.mgr.Touch()
	result := agent.Exec(r.Context(), req.Cmd, resolved, timeout, 64<<10)
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleTerm(w http.ResponseWriter, r *http.Request) {
	if !s.authorized(w, r) {
		return
	}
	s.mgr.Wake()
	tmux := "/usr/bin/tmux"
	if _, err := os.Stat(tmux); err != nil {
		fail(w, http.StatusServiceUnavailable, "no_tmux", "tmux not found in sandbox")
		return
	}
	cols, _ := strconv.Atoi(r.URL.Query().Get("cols"))
	rows, _ := strconv.Atoi(r.URL.Query().Get("rows"))
	conn, err := s.ws.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	conn.SetReadLimit(1 << 20)
	_ = term.EnsureSession(tmux, "pigo", s.cfg.Workspace)
	err = term.Attach(r.Context(), conn, term.Options{
		Tmux:    tmux,
		Session: "pigo",
		Workdir: s.cfg.Workspace,
		Cols:    cols,
		Rows:    rows,
		OnOpen:  s.mgr.SessionStart,
		OnClose: s.mgr.SessionEnd,
	})
	if err != nil && !websocket.IsCloseError(err, websocket.CloseNormalClosure) {
		_ = conn.WriteControl(websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.CloseInternalServerErr, err.Error()),
			time.Now().Add(time.Second))
	}
}

// authorized reads the token freshly on every write so the host can rotate it
// between sandbox restarts. Missing token file means writes are refused.
func (s *Server) authorized(w http.ResponseWriter, r *http.Request) bool {
	want, err := os.ReadFile(s.cfg.TokenFile)
	if err != nil {
		fail(w, http.StatusServiceUnavailable, "no_token", "token file missing; restart the sandbox")
		return false
	}
	expected := strings.TrimSpace(string(want))
	if expected == "" {
		fail(w, http.StatusServiceUnavailable, "no_token", "token file empty")
		return false
	}
	got := r.Header.Get("X-Pigo-Token")
	if got == "" {
		auth := r.Header.Get("Authorization")
		if strings.HasPrefix(auth, "Bearer ") {
			got = strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
		}
	}
	if got == "" {
		got = r.URL.Query().Get("token")
	}
	if subtle.ConstantTimeCompare([]byte(got), []byte(expected)) != 1 {
		fail(w, http.StatusUnauthorized, "unauthorized", "missing or invalid token")
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, code int, kind, msg string) {
	writeJSON(w, code, map[string]any{"error": kind, "message": msg})
}

func dirSizeKB(dir string) int64 {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	var total int64
	for _, e := range entries {
		if info, err := e.Info(); err == nil {
			total += info.Size()
		}
	}
	return total / 1024
}
