package config

import (
	"path/filepath"
	"testing"
)

// Regression: PIGO_AGENTS/PIGO_ROOT must keep pointing agents.d at the manifest
// directory; an empty AgentDir silently produced zero units.
func TestAgentDirDefaultsUnderPigoRoot(t *testing.T) {
	t.Setenv("PIGO_ROOT", "/opt/pigo")
	t.Setenv("PIGO_AGENTS", "")
	c := Load()
	if c.AgentDir != filepath.Join("/opt/pigo", "agents.d") {
		t.Fatalf("AgentDir = %q", c.AgentDir)
	}
	if c.PiAgentDir == c.AgentDir {
		t.Fatalf("Pi agent dir must not alias agents.d: %q", c.PiAgentDir)
	}
}

func TestPolicyFallback(t *testing.T) {
	t.Setenv("PIGO_POLICY", "sometimes")
	if got := Load().Policy; got != "on-demand" {
		t.Fatalf("policy = %q", got)
	}
	t.Setenv("PIGO_POLICY", "always")
	if got := Load().Policy; got != "always" {
		t.Fatalf("policy = %q", got)
	}
}
