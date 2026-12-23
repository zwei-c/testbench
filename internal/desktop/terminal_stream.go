package desktop

import (
	"context"
	"encoding/json"

	"testbench/internal/localterm"
	"testbench/internal/ssh"
)

const (
	terminalFrameData    byte = 0
	terminalFrameControl byte = 1
)

// BinaryStreamConn is the subset of Wails v3 StreamConn used by terminal and
// VNC stream handlers. Keeping it as an interface makes the protocol testable
// without a Wails runtime.
type BinaryStreamConn interface {
	Context() context.Context
	Receive() ([]byte, error)
	Send([]byte) error
	Close() error
}

// TerminalSessionOps is the transport-independent terminal surface shared by
// SSH and local shell sessions.
type TerminalSessionOps interface {
	Attach(*ssh.WSSubscriber) ([]byte, error)
	Detach(*ssh.WSSubscriber)
	WriteInput([]byte) error
	Resize(cols, rows int) error
}

// TerminalSessionResolver looks up a live terminal session by ID.
type TerminalSessionResolver interface {
	ResolveTerminalSession(sessionID string) (session TerminalSessionOps, banner string, ok bool)
}

type sshTerminalResolver struct {
	sessions *ssh.SessionManager
}

func (r sshTerminalResolver) ResolveTerminalSession(sessionID string) (TerminalSessionOps, string, bool) {
	if r.sessions == nil {
		return nil, "", false
	}
	ts, ok := r.sessions.Get(sessionID)
	if !ok {
		return nil, "", false
	}
	return ts, ts.RemoteBanner, true
}

// terminalSessionResolver resolves both local shells and SSH terminals.
type terminalSessionResolver struct {
	local *localterm.Manager
	ssh   *ssh.SessionManager
}

func (r terminalSessionResolver) ResolveTerminalSession(sessionID string) (TerminalSessionOps, string, bool) {
	if r.local != nil {
		if sess, ok := r.local.Get(sessionID); ok {
			return sess, sess.RemoteBanner, true
		}
	}
	return sshTerminalResolver{sessions: r.ssh}.ResolveTerminalSession(sessionID)
}

func terminalDataFrame(data []byte) []byte {
	frame := make([]byte, len(data)+1)
	frame[0] = terminalFrameData
	copy(frame[1:], data)
	return frame
}

func terminalControlFrame(payload []byte) []byte {
	frame := make([]byte, len(payload)+1)
	frame[0] = terminalFrameControl
	copy(frame[1:], payload)
	return frame
}

// ServeTerminalHandshake reads the initial attach control frame and then
// serves the session. The stream name is fixed ("terminal"), so the handler
// map never grows with session IDs.
func ServeTerminalHandshake(conn BinaryStreamConn, sessions *ssh.SessionManager) {
	ServeTerminalHandshakeWithResolver(conn, sshTerminalResolver{sessions: sessions})
}

// ServeTerminalHandshakeWithResolver reads the initial attach control frame and
// routes the fixed "terminal" stream to either a local shell or an SSH session.
func ServeTerminalHandshakeWithResolver(conn BinaryStreamConn, resolver TerminalSessionResolver) {
	if conn == nil || resolver == nil {
		return
	}
	frame, err := conn.Receive()
	if err != nil {
		_ = conn.Close()
		return
	}
	if len(frame) == 0 || frame[0] != terminalFrameControl {
		_ = conn.Send(terminalControlFrame(mustJSON(map[string]any{
			"type":    "error",
			"message": "terminal attach frame required",
		})))
		_ = conn.Close()
		return
	}
	var attach struct {
		Type      string `json:"type"`
		SessionID string `json:"session_id"`
	}
	if json.Unmarshal(frame[1:], &attach) != nil || attach.Type != "attach" || attach.SessionID == "" {
		_ = conn.Send(terminalControlFrame(mustJSON(map[string]any{
			"type":    "error",
			"message": "invalid terminal attach frame",
		})))
		_ = conn.Close()
		return
	}
	ServeTerminalStreamWithResolver(conn, resolver, attach.SessionID)
}

// ServeTerminalStream attaches a Wails v3 GoStream to a live SSH terminal
// session. Framing: first byte 0 = PTY bytes, 1 = JSON control frame.
func ServeTerminalStream(conn BinaryStreamConn, sessions *ssh.SessionManager, sessionID string) {
	ServeTerminalStreamWithResolver(conn, sshTerminalResolver{sessions: sessions}, sessionID)
}

// ServeTerminalStreamWithResolver attaches the stream to a live SSH or local
// terminal session. Framing: first byte 0 = PTY bytes, 1 = JSON control frame.
func ServeTerminalStreamWithResolver(conn BinaryStreamConn, resolver TerminalSessionResolver, sessionID string) {
	if conn == nil || resolver == nil {
		return
	}
	// Ensure the Wails stream closes with the handler, including error paths.
	defer func() { _ = conn.Close() }()
	ts, banner, ok := resolver.ResolveTerminalSession(sessionID)
	if !ok {
		_ = conn.Send(terminalControlFrame(mustJSON(map[string]any{
			"type":    "error",
			"message": "session not found or expired",
		})))
		return
	}

	sub := ssh.NewWSSubscriber()
	replay, err := ts.Attach(sub)
	if err != nil {
		_ = conn.Send(terminalControlFrame(mustJSON(map[string]any{
			"type":    "error",
			"message": err.Error(),
		})))
		return
	}
	defer func() {
		sub.Close()
		ts.Detach(sub)
	}()

	ctx := conn.Context()
	if err := conn.Send(terminalControlFrame(mustJSON(map[string]any{
		"type":   "status",
		"state":  "active",
		"banner": banner,
	}))); err != nil {
		return
	}
	if len(replay) > 0 {
		if err := conn.Send(terminalDataFrame(replay)); err != nil {
			return
		}
	}

	done := make(chan struct{})
	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		for {
			select {
			case <-ctx.Done():
				return
			case <-done:
				return
			case <-sub.Done():
				// Remote session ended or the subscriber was evicted; close the
				// Wails stream so the blocked Receive below returns and the
				// frontend receives a close event.
				_ = conn.Close()
				return
			case f := <-sub.Send:
				var frame []byte
				if f.Binary {
					frame = terminalDataFrame(f.Data)
				} else {
					frame = terminalControlFrame(f.Data)
				}
				if err := conn.Send(frame); err != nil {
					return
				}
			}
		}
	}()

	for {
		frame, err := conn.Receive()
		if err != nil {
			break
		}
		if len(frame) == 0 {
			continue
		}
		kind := frame[0]
		payload := frame[1:]
		switch kind {
		case terminalFrameData:
			if err := ts.WriteInput(payload); err != nil {
				goto doneReading
			}
		case terminalFrameControl:
			var ctrl struct {
				Type string `json:"type"`
				Cols int    `json:"cols"`
				Rows int    `json:"rows"`
			}
			if json.Unmarshal(payload, &ctrl) != nil {
				continue
			}
			switch ctrl.Type {
			case "resize":
				_ = ts.Resize(ctrl.Cols, ctrl.Rows)
			case "ping":
				pong := mustJSON(map[string]string{"type": "pong"})
				select {
				case sub.Send <- ssh.WSFrame{Binary: false, Data: pong}:
				default:
				}
			}
		}
	}

doneReading:
	close(done)
	select {
	case <-writerDone:
	case <-ctx.Done():
		<-writerDone
	}
}

func mustJSON(v any) []byte {
	data, err := json.Marshal(v)
	if err != nil {
		return []byte("{}")
	}
	return data
}
