package plugin

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestSourceValidation(t *testing.T) {
	good := []string{"npm:@acme/tools", "git:github.com/acme/tools", "https://github.com/acme/tools", "./local"}
	for _, s := range good {
		if err := allowedSource(s); err != nil {
			t.Fatalf("%q rejected: %v", s, err)
		}
	}
	bad := []string{"", " npm:x", "--force", "npm:x; rm -rf /", "$(id)", "npm:x`id`", "plain-package"}
	for _, s := range bad {
		if err := allowedSource(s); err == nil {
			t.Fatalf("%q accepted", s)
		}
	}
}

func TestEnableDisableRoundTripsSettings(t *testing.T) {
	dir := t.TempDir()
	settingsPath := filepath.Join(dir, "agent", "settings.json")
	statePath := filepath.Join(dir, "state", "plugins.json")
	if err := os.MkdirAll(filepath.Dir(settingsPath), 0o755); err != nil {
		t.Fatal(err)
	}
	seed := `{"theme":"dark","packages":[{"source":"npm:keep"},{"source":"npm:drop","extensions":["extensions/*.ts"]}]}`
	if err := os.WriteFile(settingsPath, []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}
	m := Load(settingsPath, statePath, dir, "/bin/true")

	items := m.List()
	if len(items) != 2 {
		t.Fatalf("items = %+v", items)
	}
	if res := m.SetEnabled("npm:drop", false); !res.OK {
		t.Fatalf("disable failed: %+v", res)
	}
	items = m.List()
	var drop Item
	for _, it := range items {
		if it.Source == "npm:drop" {
			drop = it
		}
	}
	if drop.Enabled {
		t.Fatalf("npm:drop still enabled: %+v", items)
	}
	// Unrelated settings survive the rewrite.
	raw, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	var all map[string]any
	if err := json.Unmarshal(raw, &all); err != nil {
		t.Fatal(err)
	}
	if all["theme"] != "dark" {
		t.Fatalf("theme lost: %s", raw)
	}
	pkgs := all["packages"].([]any)
	if len(pkgs) != 1 {
		t.Fatalf("packages after disable: %s", raw)
	}

	// A new manager (control-plane restart) must remember the disabled entry.
	m2 := Load(settingsPath, statePath, dir, "/bin/true")
	items = m2.List()
	drop = Item{}
	for _, it := range items {
		if it.Source == "npm:drop" {
			drop = it
		}
	}
	if drop.Source == "" || drop.Enabled {
		t.Fatalf("disabled state not persisted: %+v", items)
	}
	if res := m2.SetEnabled("npm:drop", true); !res.OK {
		t.Fatalf("enable failed: %+v", res)
	}
	raw, _ = os.ReadFile(settingsPath)
	if len(m2.List()) != 2 || !contains(string(raw), `"extensions"`) {
		t.Fatalf("re-enable lost the package entry: %s", raw)
	}
	if res := m2.SetEnabled("npm:missing", false); res.OK {
		t.Fatal("disabling an unknown package should fail")
	}
}

func contains(haystack, needle string) bool {
	return len(needle) == 0 || (len(haystack) >= len(needle) && indexOf(haystack, needle) >= 0)
}

func indexOf(h, n string) int {
	for i := 0; i+len(n) <= len(h); i++ {
		if h[i:i+len(n)] == n {
			return i
		}
	}
	return -1
}
