package desktop

import (
	"context"
	"encoding/json"

	"testbench/internal/vnc"
)

type vncStreamBridge struct {
	conn BinaryStreamConn
}

func (b vncStreamBridge) ReadBinary(ctx context.Context) ([]byte, error) {
	// Wails StreamConn.Receive blocks until a frame arrives or Close is called.
	// When the remote RFB side disconnects, ServeLocalBridge cancels bridgeCtx;
	// close the stream so Receive unblocks and noVNC sees the disconnect.
	stop := context.AfterFunc(ctx, func() {
		_ = b.conn.Close()
	})
	data, err := b.conn.Receive()
	stop()
	if err != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return data, err
}

func (b vncStreamBridge) WriteBinary(_ context.Context, data []byte) error {
	// StreamConn.Send queues the slice without copying; ServeLocalBridge reuses
	// its read buffer, so copy before handing the frame to Wails.
	copied := append([]byte(nil), data...)
	return b.conn.Send(copied)
}

// ServeVNCHandshake reads the initial attach control frame on the fixed "vnc"
// stream and replies with a ready control frame before raw RFB bridging starts.
func ServeVNCHandshake(conn BinaryStreamConn, mgr *vnc.Manager) {
	if conn == nil || mgr == nil {
		return
	}
	frame, err := conn.Receive()
	if err != nil {
		_ = conn.Close()
		return
	}
	ok := false
	sessionID := ""
	if len(frame) > 0 && frame[0] == terminalFrameControl {
		var attach struct {
			Type      string `json:"type"`
			SessionID string `json:"session_id"`
		}
		if json.Unmarshal(frame[1:], &attach) == nil && attach.Type == "attach" && attach.SessionID != "" {
			sessionID = attach.SessionID
			ok = true
		}
	}
	if !ok {
		_ = conn.Send(terminalControlFrame(mustJSON(map[string]any{
			"type":    "error",
			"message": "invalid vnc attach frame",
		})))
		_ = conn.Close()
		return
	}
	sess, err := mgr.AcquireForAttach(sessionID)
	if err != nil {
		_ = conn.Send(terminalControlFrame(mustJSON(map[string]any{
			"type":    "error",
			"message": err.Error(),
		})))
		_ = conn.Close()
		return
	}
	if err := conn.Send(terminalControlFrame(mustJSON(map[string]any{
		"type":       "ready",
		"session_id": sessionID,
	}))); err != nil {
		_ = sess.Close()
		_ = conn.Close()
		return
	}
	defer func() { _ = conn.Close() }()
	serveVNCBridge(conn, sess)
}

// ServeVNCStream attaches a Wails v3 GoStream to a VNC session created by
// ServeVNCStream attaches a Wails v3 GoStream to a VNC session created by
// VNCService.CreateSession. noVNC receives the WailsSocket as its raw
// WebSocket-like channel (RFB bytes are not framed).
func ServeVNCStream(conn BinaryStreamConn, mgr *vnc.Manager, sessionID string) {
	if conn == nil || mgr == nil {
		return
	}
	defer func() { _ = conn.Close() }()
	sess, err := mgr.AcquireForAttach(sessionID)
	if err != nil {
		return
	}
	serveVNCBridge(conn, sess)
}

func serveVNCBridge(conn BinaryStreamConn, sess *vnc.Session) {
	if conn == nil || sess == nil {
		return
	}
	defer func() {
		_ = sess.Close()
	}()
	_ = sess.ServeLocalBridge(conn.Context(), vncStreamBridge{conn: conn})
}
