// Package term bridges a WebSocket to a tmux client running under a real pty.
// tmux owns the terminal state; this package never interprets escape
// sequences. xterm.js in the app is the display.
package term

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"time"

	"github.com/creack/pty"
	"github.com/gorilla/websocket"
)

type Options struct {
	Tmux    string // path to tmux, default /usr/bin/tmux
	Session string // tmux session name, default "pigo"
	Workdir string
	Cols    int
	Rows    int
	OnOpen  func()
	OnClose func()
}

type clientMsg struct {
	Type string `json:"type"`
	Cols int    `json:"cols"`
	Rows int    `json:"rows"`
}

// EnsureSession creates the detached session used by both the app and ssh.
func EnsureSession(tmux, session, workdir string) error {
	check := exec.Command(tmux, "has-session", "-t", session)
	if err := check.Run(); err == nil {
		setOptions(tmux, session)
		return nil
	}
	mk := exec.Command(tmux, "-u", "new-session", "-d", "-s", session, "-c", workdir)
	mk.Env = append(os.Environ(), "TERM=xterm-256color")
	if out, err := mk.CombinedOutput(); err != nil {
		return errors.New("tmux new-session: " + err.Error() + ": " + string(out))
	}
	setOptions(tmux, session)
	return nil
}

func setOptions(tmux, session string) {
	for _, args := range [][]string{
		{"set-option", "-g", "window-size", "latest"},
		{"set-option", "-g", "default-terminal", "tmux-256color"},
		{"set-option", "-g", "history-limit", "20000"},
		{"set-option", "-g", "mouse", "on"},
		{"set-option", "-g", "escape-time", "10"},
	} {
		_ = exec.Command(tmux, args...).Run()
	}
}

func Attach(ctx context.Context, conn *websocket.Conn, o Options) error {
	if o.Tmux == "" {
		o.Tmux = "/usr/bin/tmux"
	}
	if o.Session == "" {
		o.Session = "pigo"
	}
	if o.Cols <= 0 {
		o.Cols = 100
	}
	if o.Rows <= 0 {
		o.Rows = 30
	}
	if o.OnOpen != nil {
		o.OnOpen()
	}
	if o.OnClose != nil {
		defer o.OnClose()
	}

	cmd := exec.Command(o.Tmux, "-u", "attach", "-t", o.Session)
	cmd.Dir = o.Workdir
	cmd.Env = append(os.Environ(), "TERM=xterm-256color", "LANG=C.UTF-8")
	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: uint16(o.Cols), Rows: uint16(o.Rows)})
	if err != nil {
		return err
	}
	defer func() {
		ptmx.Close()
		if cmd.Process != nil {
			_ = cmd.Process.Signal(os.Interrupt)
		}
		done := make(chan struct{})
		go func() { _ = cmd.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
		}
	}()

	// Browser -> pty.
	go func() {
		for {
			mt, data, err := conn.ReadMessage()
			if err != nil {
				ptmx.Close()
				return
			}
			if mt == websocket.BinaryMessage {
				if _, err := ptmx.Write(data); err != nil {
					return
				}
				continue
			}
			var m clientMsg
			if err := json.Unmarshal(data, &m); err != nil {
				continue
			}
			if m.Type == "resize" && m.Cols > 0 && m.Rows > 0 {
				_ = pty.Setsize(ptmx, &pty.Winsize{Cols: uint16(m.Cols), Rows: uint16(m.Rows)})
				_ = exec.Command(o.Tmux, "resize-window", "-t", o.Session, "-x", itoa(m.Cols), "-y", itoa(m.Rows)).Run()
			}
		}
	}()

	// pty -> browser.
	buf := make([]byte, 32*1024)
	for {
		select {
		case <-ctx.Done():
			return context.Canceled
		default:
		}
		n, err := ptmx.Read(buf)
		if n > 0 {
			_ = conn.SetWriteDeadline(time.Now().Add(30 * time.Second))
			if werr := conn.WriteMessage(websocket.BinaryMessage, buf[:n]); werr != nil {
				return werr
			}
		}
		if err != nil {
			if errors.Is(err, os.ErrClosed) {
				return nil
			}
			return err
		}
	}
}

func itoa(v int) string {
	if v == 0 {
		return "0"
	}
	var b [8]byte
	i := len(b)
	for v > 0 {
		i--
		b[i] = byte('0' + v%10)
		v /= 10
	}
	return string(b[i:])
}
