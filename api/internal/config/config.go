// Package config resolves the control plane's paths and tunables.
// Everything is overridable by environment so the same binary runs on a phone,
// in a container and under proot without recompiling.
package config

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Version is the control-plane version, also reported by /api/status.
const Version = "0.1.0"

type Config struct {
	Listen     string
	PigoRoot   string
	AgentDir   string
	Workspace  string
	StateDir   string
	LogDir     string
	TokenFile  string
	Policy     string // "always" disables idle pausing; "on-demand" honours manifests
	SSHPort    int
	BootT0     time.Time // when the app started extracting/launching, for cold-start timing
	LogCapByte int64
	APKVersion string
	// Chat side: one directory tree for sessions, one shared agent config dir.
	SessionsDir string
	PiAgentDir  string // Pi's --agent-dir (auth + settings + packages)
	PiBin       string
}

func Load() Config {
	c := Config{
		Listen:     env("PIGO_LISTEN", "127.0.0.1:8787"),
		PigoRoot:   env("PIGO_ROOT", "/opt/pigo"),
		Workspace:  env("PIGO_WORKSPACE", "/workspace"),
		StateDir:   env("PIGO_STATE", "/var/lib/pigo"),
		LogDir:     env("PIGO_LOG", "/var/log/pigo"),
		TokenFile:  env("PIGO_TOKEN_FILE", "/run/pigo/token"),
		Policy:     env("PIGO_POLICY", "on-demand"),
		SSHPort:    envInt("PIGO_SSH_PORT", 2222),
		LogCapByte: 20 << 20,
		APKVersion: env("PIGO_APK_VERSION", "unknown"),
		BootT0:     time.Now(),
	}
	c.AgentDir = env("PIGO_AGENTS", filepath.Join(c.PigoRoot, "agents.d"))
	c.PiAgentDir = env("PIGO_PI_AGENT_DIR", filepath.Join(c.Workspace, ".pi"))
	c.SessionsDir = env("PIGO_SESSIONS", filepath.Join(c.Workspace, "sessions"))
	c.PiBin = env("PIGO_PI_BIN", "/usr/local/bin/pi")
	if v := env("PIGO_LOG_CAP_MB", ""); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
			c.LogCapByte = n << 20
		}
	}
	if ms := env("PIGO_BOOT_T0_MS", ""); ms != "" {
		if n, err := strconv.ParseInt(ms, 10, 64); err == nil && n > 0 {
			c.BootT0 = time.UnixMilli(n)
		}
	}
	if c.Policy != "always" && c.Policy != "on-demand" {
		c.Policy = "on-demand"
	}
	return c
}

// PiEnv returns environment that keeps the sandboxed Pi on the version the
// rootfs was built with. Pi self-updates by default, which would drift away
// from the version the app reports in /api/status.
func (c Config) PiEnv() []string {
	raw, err := os.ReadFile(filepath.Join(c.PigoRoot, "etc", "pi-version"))
	if err != nil {
		return nil
	}
	ver := strings.TrimSpace(strings.SplitN(string(raw), "\n", 2)[0])
	if ver == "" || ver == "none" {
		return nil
	}
	return []string{"PI_SELF_UPDATE_COMMAND=npm install -g @earendil-works/pi-coding-agent@" + ver}
}

func env(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}

func envInt(k string, def int) int {
	if v := os.Getenv(k); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}
