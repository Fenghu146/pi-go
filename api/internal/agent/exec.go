package agent

import (
	"bytes"
	"context"
	"os/exec"
	"sync"
	"syscall"
	"time"
)

type ExecResult struct {
	Exit       int    `json:"exit"`
	Output     string `json:"output"`
	Truncated  bool   `json:"truncated"`
	DurationMs int64  `json:"duration_ms"`
}

// Exec runs a shell command inside the sandbox with a hard timeout and a
// bounded output buffer. It is the non-interactive twin of /api/term.
func Exec(parent context.Context, command, cwd string, timeout time.Duration, maxOutput int) ExecResult {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	if maxOutput <= 0 {
		maxOutput = 64 << 10
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	started := time.Now()
	cmd := exec.CommandContext(ctx, "/bin/bash", "-lc", command)
	cmd.Dir = cwd
	cmd.Env = []string{
		"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
		"HOME=/root", "LANG=C.UTF-8", "TERM=dumb",
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	buf := &capBuffer{max: maxOutput}
	cmd.Stdout = buf
	cmd.Stderr = buf
	err := cmd.Run()
	res := ExecResult{Output: buf.String(), Truncated: buf.truncated, DurationMs: time.Since(started).Milliseconds()}
	if err != nil {
		res.Exit = exitCode(err)
		if ctx.Err() == context.DeadlineExceeded {
			res.Exit = 124
			res.Output += "\n[timeout after " + timeout.String() + "]"
		}
	}
	return res
}

type capBuffer struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	max       int
	truncated bool
}

func (b *capBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.buf.Len() >= b.max {
		b.truncated = true
		return len(p), nil
	}
	room := b.max - b.buf.Len()
	if len(p) > room {
		b.buf.Write(p[:room])
		b.truncated = true
		return len(p), nil
	}
	b.buf.Write(p)
	return len(p), nil
}

func (b *capBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
