package pathguard

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCleanAcceptsAndNormalises(t *testing.T) {
	root := t.TempDir()
	cases := map[string]string{
		"/workspace":            "/workspace",
		"/workspace/a/b":        "/workspace/a/b",
		"/workspace//a/./b/":    "/workspace/a/b",
		"/workspace/inbox/x.md": "/workspace/inbox/x.md",
	}
	for in, want := range cases {
		got, err := Clean(in, "/workspace")
		if err != nil {
			t.Fatalf("Clean(%q) error: %v (root %s)", in, err, root)
		}
		if got != want {
			t.Fatalf("Clean(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCleanRejects(t *testing.T) {
	cases := []struct {
		name string
		in   string
	}{
		{"empty", ""},
		{"relative", "workspace/x"},
		{"nul", "/workspace/x\x00.png"},
		{"traversal", "/workspace/../../etc/passwd"},
		{"traversal-inner", "/workspace/a/../../../etc/passwd"},
		{"outside", "/etc/passwd"},
		{"prefix-trick", "/workspace-evil/x"},
		{"control", "/workspace/a\x1bb"},
		{"line-sep", "/workspace/a\u2028b"},
		{"rtl-override", "/workspace/a\u202eb"},
		{"zero-width", "/workspace/a\u200bb"},
		{"backslash", "/workspace/a\\b"},
	}
	for _, c := range cases {
		if got, err := Clean(c.in, "/workspace"); err == nil {
			t.Fatalf("%s: Clean(%q) = %q, want error", c.name, c.in, got)
		}
	}
}

func TestResolveFollowsSafeSymlink(t *testing.T) {
	root := t.TempDir()
	ws := filepath.Join(root, "workspace")
	if err := os.MkdirAll(filepath.Join(ws, "real"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "real", "f"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("real", filepath.Join(ws, "link")); err != nil {
		t.Fatal(err)
	}
	got, err := Resolve(filepath.Join(ws, "link", "f"), ws)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	want := filepath.Join(ws, "real", "f")
	if got != want {
		t.Fatalf("Resolve = %q, want %q", got, want)
	}
}

func TestResolveRejectsEscapingSymlink(t *testing.T) {
	root := t.TempDir()
	ws := filepath.Join(root, "workspace")
	outside := filepath.Join(root, "outside")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "secret"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(ws, "escape")); err != nil {
		t.Fatal(err)
	}
	if got, err := Resolve(filepath.Join(ws, "escape", "secret"), ws); err == nil {
		t.Fatalf("Resolve followed escaping symlink to %q", got)
	}
	if err := os.Symlink(filepath.Join(outside, "secret"), filepath.Join(ws, "hook")); err != nil {
		t.Fatal(err)
	}
	if got, err := Resolve(filepath.Join(ws, "hook"), ws); err == nil {
		t.Fatalf("Resolve followed escaping file symlink to %q", got)
	}
}

func TestResolveRejectsDanglingSymlink(t *testing.T) {
	root := t.TempDir()
	ws := filepath.Join(root, "workspace")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(ws, "gone"), filepath.Join(ws, "dangling")); err != nil {
		t.Fatal(err)
	}
	_, err := Resolve(filepath.Join(ws, "dangling"), ws)
	if err == nil || !strings.Contains(err.Error(), "symlink target missing") {
		t.Fatalf("Resolve(dangling) err = %v, want dangling error", err)
	}
}

func TestResolveAllowsMissingTail(t *testing.T) {
	root := t.TempDir()
	ws := filepath.Join(root, "workspace")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := Resolve(filepath.Join(ws, "inbox", "new.txt"), ws)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if got != filepath.Join(ws, "inbox", "new.txt") {
		t.Fatalf("got %q", got)
	}
}

func TestSafeJoin(t *testing.T) {
	root := t.TempDir()
	if _, err := SafeJoin(root, "../x"); err == nil {
		t.Fatal("SafeJoin accepted traversal")
	}
	if _, err := SafeJoin(root, "/etc/passwd"); err == nil {
		t.Fatal("SafeJoin accepted absolute path")
	}
	got, err := SafeJoin(root, "a/b")
	if err != nil {
		t.Fatalf("SafeJoin: %v", err)
	}
	if got != filepath.Join(root, "a/b") {
		t.Fatalf("got %q", got)
	}
}
