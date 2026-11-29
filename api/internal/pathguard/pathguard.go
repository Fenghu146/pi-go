// Package pathguard implements Pi-go's single path contract for the sandbox.
//
// Two entry points:
//
//	Clean  - pure lexical check of an untrusted path (no filesystem access).
//	Resolve - host-side check that walks each segment with Lstat, refusing
//	          symlinks that point outside an allowed root, symlink loops and
//	          dangling links, then re-verifies the canonical result.
//
// The rule is intentionally strict: a path is accepted only if it lexically
// lands under one of the allowed roots and its on-disk resolution still does.
package pathguard

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

var (
	ErrEmpty      = errors.New("pathguard: empty path")
	ErrNul        = errors.New("pathguard: NUL byte in path")
	ErrControl    = errors.New("pathguard: control or format character in path")
	ErrEscape     = errors.New("pathguard: path escapes allowed roots")
	ErrSymlink    = errors.New("pathguard: symlink escapes allowed roots")
	ErrDangling   = errors.New("pathguard: symlink target missing")
	ErrNotAbs     = errors.New("pathguard: path must be absolute")
	ErrDepth      = errors.New("pathguard: path too deep")
	ErrBadSegment = errors.New("pathguard: invalid path segment")
)

// MaxDepth bounds segment count so a hostile path cannot pin the checker.
const MaxDepth = 64

// Clean validates s lexically and returns an absolute, cleaned path that is
// guaranteed to sit under one of roots. It does not touch the filesystem.
func Clean(s string, roots ...string) (string, error) {
	if s == "" {
		return "", ErrEmpty
	}
	if strings.ContainsRune(s, 0) {
		return "", ErrNul
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f || unicode.Is(unicode.Cf, r) ||
			r == '\u2028' || r == '\u2029' || r == '\uFFFD' {
			return "", fmt.Errorf("%w: U+%04X", ErrControl, r)
		}
	}
	if !strings.HasPrefix(s, "/") {
		return "", ErrNotAbs
	}
	if len(strings.Split(s, "/")) > MaxDepth {
		return "", ErrDepth
	}
	// Reject traversal segments before cleaning: "a/../b" is legal-looking but
	// callers should not be able to hand us partially resolved paths.
	for _, seg := range strings.Split(s, "/") {
		if seg == ".." {
			return "", fmt.Errorf("%w: %q", ErrEscape, s)
		}
		if strings.Contains(seg, "\\") {
			return "", ErrBadSegment
		}
	}
	clean := filepath.Clean(s)
	if underAny(clean, roots) {
		return clean, nil
	}
	return "", fmt.Errorf("%w: %q", ErrEscape, s)
}

// Resolve validates s lexically, then resolves it on disk segment by segment
// with Lstat. A symlink is followed only if every hop stays inside roots; the
// final canonical path must also sit inside roots.
func Resolve(s string, roots ...string) (string, error) {
	clean, err := Clean(s, roots...)
	if err != nil {
		return "", err
	}
	canon, err := walk(clean, roots, 0)
	if err != nil {
		return "", err
	}
	if !underAny(canon, roots) {
		return "", fmt.Errorf("%w: %q -> %q", ErrSymlink, s, canon)
	}
	return canon, nil
}

// walk resolves path component by component. total is the fully resolved
// target of the previous symlink hop ("" for a plain path).
func walk(path string, roots []string, depth int) (string, error) {
	if depth > MaxDepth {
		return "", ErrDepth
	}
	segs := strings.Split(strings.TrimPrefix(path, "/"), "/")
	var resolved strings.Builder
	for i, seg := range segs {
		if seg == "" || seg == "." {
			continue
		}
		resolved.WriteString("/")
		resolved.WriteString(seg)
		cur := resolved.String()
		fi, err := os.Lstat(cur)
		if err != nil {
			if os.IsNotExist(err) {
				// Missing tail is fine for writes: keep the lexical remainder.
				tail := filepath.Clean(cur + "/" + strings.Join(segs[i+1:], "/"))
				if underAny(tail, roots) {
					return tail, nil
				}
				return "", fmt.Errorf("%w: %q", ErrEscape, tail)
			}
			return "", err
		}
		if fi.Mode()&os.ModeSymlink == 0 {
			continue
		}
		target, err := os.Readlink(cur)
		if err != nil {
			return "", err
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(filepath.Dir(cur), target)
		}
		target = filepath.Clean(target)
		if _, err := os.Lstat(target); err != nil {
			if os.IsNotExist(err) {
				return "", fmt.Errorf("%w: %q -> %q", ErrDangling, cur, target)
			}
			return "", err
		}
		resolved.Reset()
		next, err := walk(target, roots, depth+1)
		if err != nil {
			return "", err
		}
		resolved.WriteString(next)
	}
	out := resolved.String()
	if out == "" {
		out = "/"
	}
	return out, nil
}

func underAny(p string, roots []string) bool {
	if len(roots) == 0 {
		return false
	}
	for _, root := range roots {
		root = filepath.Clean(root)
		if p == root {
			return true
		}
		if strings.HasPrefix(p, root+"/") {
			return true
		}
	}
	return false
}

// SafeJoin joins rel onto root, rejecting absolute input and traversal.
func SafeJoin(root, rel string) (string, error) {
	if rel == "" {
		return root, nil
	}
	if strings.HasPrefix(rel, "/") {
		return "", fmt.Errorf("%w: absolute join %q", ErrEscape, rel)
	}
	joined, err := Clean(filepath.Join(root, rel), root)
	if err != nil {
		return "", err
	}
	return Resolve(joined, root)
}
