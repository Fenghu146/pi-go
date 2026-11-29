package agent

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// unitWriter turns a child's stdout/stderr into prefixed, line-oriented log
// entries so /api/logs stays readable even for chatty TUIs.
type unitWriter struct {
	u      *Unit
	prefix string
	mu     sync.Mutex
	buf    []byte
}

const maxPartial = 8 << 10

func (w *unitWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.u.log == nil {
		return len(p), nil
	}
	w.buf = append(w.buf, p...)
	for {
		i := bytes.IndexByte(w.buf, '\n')
		if i < 0 {
			break
		}
		w.emit(w.buf[:i])
		w.buf = w.buf[i+1:]
	}
	if len(w.buf) > maxPartial {
		w.emit(w.buf)
		w.buf = w.buf[:0]
	}
	return len(p), nil
}

func (w *unitWriter) emit(line []byte) {
	line = bytes.TrimRight(line, "\r")
	fmt.Fprintf(w.u.log, "%s [%s/%s] %s\n",
		time.Now().UTC().Format("2006-01-02T15:04:05Z"), w.u.Name, w.prefix,
		strings.Map(printable, string(line)))
}

// printable drops terminal escape sequences' control bytes but keeps text.
func printable(r rune) rune {
	switch {
	case r == '\t':
		return r
	case r < 0x20, r == 0x7f:
		return -1
	}
	return r
}

func newLineScanner(r io.Reader) *bufio.Scanner {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 8*1024), 256*1024)
	return sc
}

// healthLoop probes the unit and kills it after three consecutive failures so
// the supervisor's backoff takes over. The first success fires OnReady.
func (m *Manager) healthLoop(u *Unit, ctx context.Context, cmd *exec.Cmd, cancel context.CancelFunc) {
	h := u.M.Health
	if h.Type == "none" || h.Type == "" {
		m.readyState(u.Name, true)
		return
	}
	interval := 2 * time.Second
	fails := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(interval):
		}
		if err := probe(ctx, h); err != nil {
			fails++
			if fails >= 3 {
				u.logf("health check failed %d times (%v), restarting", fails, err)
				m.readyState(u.Name, false)
				cancel()
				return
			}
			continue
		}
		fails = 0
		m.readyState(u.Name, true)
	}
}

func probe(parent context.Context, h Health) error {
	timeout := time.Duration(h.Timeout) * time.Second
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	switch h.Type {
	case "tcp":
		var d net.Dialer
		conn, err := d.DialContext(ctx, "tcp", h.Target)
		if err != nil {
			return err
		}
		conn.Close()
		return nil
	case "http":
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, h.Target, nil)
		if err != nil {
			return err
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		if resp.StatusCode >= 500 {
			return fmt.Errorf("status %d", resp.StatusCode)
		}
		return nil
	case "cmd":
		c := exec.CommandContext(ctx, "/bin/sh", "-c", h.Target)
		if err := c.Run(); err != nil {
			return err
		}
		return nil
	default:
		return nil
	}
}
