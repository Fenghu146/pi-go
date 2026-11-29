// pigo-control is Pi-go's control plane. It supervises the units declared in
// agents.d, exposes a loopback HTTP API, and bridges WebSockets to tmux.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/pi-go/pi-go/api/internal/agent"
	"github.com/pi-go/pi-go/api/internal/api"
	"github.com/pi-go/pi-go/api/internal/config"
	"github.com/pi-go/pi-go/api/internal/plugin"
	"github.com/pi-go/pi-go/api/internal/session"
	"github.com/pi-go/pi-go/api/internal/state"
	"github.com/pi-go/pi-go/api/internal/term"
)

func main() {
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println(config.Version)
		return
	}

	cfg := config.Load()
	for _, dir := range []string{cfg.StateDir, cfg.LogDir, cfg.Workspace, cfg.SessionsDir, cfg.PiAgentDir} {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			log.Fatalf("mkdir %s: %v", dir, err)
		}
	}
	if err := loopbackOnly(cfg.Listen); err != nil {
		log.Fatalf("%v", err)
	}

	store := state.Open(cfg.StateDir)
	layers := state.NewLayers(
		filepath.Join(cfg.PigoRoot, "state", "layers.json"),
		"/opt/pigo/state/layers.json",
	)
	mgr := agent.NewManager(cfg, func() bool { return layers.Ready("extra") })
	mgr.OnReady("sshd", func(_ string, at time.Time) {
		store.Update(func(d *state.Data) {
			d.ColdStartMs = at.Sub(cfg.BootT0).Milliseconds()
			d.BootedAt = at.UTC().Format(time.RFC3339)
		})
	})

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer cancel()

	go mgr.Run(ctx)

	if err := term.EnsureSession("/usr/bin/tmux", "pigo", cfg.Workspace); err != nil {
		log.Printf("tmux session: %v", err)
	}

	sessions := session.New(cfg.SessionsDir, cfg.StateDir, cfg.AgentDir, mgr.ChatSpec)
	defer sessions.Close()
	plugins := plugin.Load(filepath.Join(cfg.PiAgentDir, "settings.json"),
		filepath.Join(cfg.StateDir, "plugins.json"), cfg.Workspace, cfg.PiBin)

	srv := api.New(cfg, mgr, store, layers, sessions, plugins)
	httpSrv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		log.Fatalf("listen %s: %v", cfg.Listen, err)
	}
	store.Update(func(d *state.Data) {
		d.ControlUpMs = time.Since(cfg.BootT0).Milliseconds()
		d.RootfsVersion = readVersion(filepath.Join(cfg.PigoRoot, "VERSION"))
	})
	log.Printf("pigo-control %s listening on %s (policy=%s, agents=%s)", config.Version, cfg.Listen, cfg.Policy, cfg.AgentDir)

	go func() {
		if err := httpSrv.Serve(ln); err != nil && err != http.ErrServerClosed {
			log.Printf("http: %v", err)
			cancel()
		}
	}()
	go trackAmpVersion(ctx, store)

	<-ctx.Done()
	shutdownCtx, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	_ = httpSrv.Shutdown(shutdownCtx)
	mgr.Stop()
	log.Printf("pigo-control stopped")
}

func readVersion(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "unknown"
	}
	return strings.TrimSpace(strings.SplitN(string(raw), "\n", 2)[0])
}

// loopbackOnly refuses to bind anywhere but 127.0.0.1/localhost: the API has a
// local token but no TLS, and it must never be reachable from the network.
func loopbackOnly(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("bad listen address %q: %w", addr, err)
	}
	if host == "localhost" {
		return nil
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("refusing to listen on %q: control plane is loopback-only", addr)
	}
	return nil
}

// trackAmpVersion records `amp version` so the status page can show the three
// version axes (APK / rootfs / amp) side by side. amp self-updates, so this is
// refreshed periodically rather than cached forever.
func trackAmpVersion(ctx context.Context, store *state.Store) {
	candidates := []string{"/usr/local/bin/amp", "/usr/bin/amp", "/opt/pigo/bin/amp"}
	refresh := func() {
		for _, bin := range candidates {
			if _, err := os.Stat(bin); err != nil {
				continue
			}
			cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
			out, err := exec.CommandContext(cctx, bin, "version").CombinedOutput()
			cancel()
			if err != nil {
				continue
			}
			line := firstLine(string(out))
			if line == "" {
				continue
			}
			store.Update(func(d *state.Data) {
				d.AmpVersion = line
				d.AmpCheckedAt = time.Now().UTC().Format(time.RFC3339)
			})
			return
		}
	}
	refresh()
	t := time.NewTicker(30 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			refresh()
		}
	}
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	line := strings.SplitN(s, "\n", 2)[0]
	if len(line) > 120 {
		line = line[:120]
	}
	return strings.TrimSpace(line)
}
