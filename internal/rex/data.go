package rex

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"fmt"

	"github.com/coder/websocket"
)

// TerminalSubprotocol is the data subprotocol for terminal blocks.
const TerminalSubprotocol = "rex.data.terminal.v1"

// RejectError is a REJECT from the data handshake.
type RejectError struct{ Reason byte }

func (e *RejectError) Error() string {
	reasons := map[byte]string{
		0x01: "unknown, expired, or used ticket",
		0x02: "already connected to this data source",
		0x03: "stream unavailable",
		0x04: "limit reached",
		0x05: "malformed handshake",
		0x06: "server failure",
		0x07: "subprotocol mismatch",
	}
	if s, ok := reasons[e.Reason]; ok {
		return "data handshake rejected: " + s
	}
	return fmt.Sprintf("data handshake rejected: reason 0x%02x", e.Reason)
}

// Stream is one data connection carrying one block's byte stream.
type Stream struct {
	ws *websocket.Conn

	// Nonce marks Rex's own in-band messages in a terminal stream.
	Nonce uint64
	// GraceMs is how long the server keeps the stream for a resume.
	GraceMs uint32

	token    [16]byte
	received uint64
}

// OpenTerminal asks for a ticket on the control connection and opens a
// terminal data stream for block. The control connection must be attached to
// session.
func (c *Conn) OpenTerminal(ctx context.Context, session, block string) (*Stream, error) {
	var tk struct {
		Ticket string `json:"ticket"`
	}
	err := c.Call(ctx, "data.connect", map[string]any{
		"session_id":  session,
		"block_id":    block,
		"data_ref_id": "terminal",
		"subprotocol": TerminalSubprotocol,
	}, &tk)
	if err != nil {
		return nil, err
	}
	ticket, err := base64.RawURLEncoding.DecodeString(tk.Ticket)
	if err != nil || len(ticket) != 16 {
		return nil, fmt.Errorf("bad ticket %q", tk.Ticket)
	}

	ws, _, err := websocket.Dial(ctx, "ws://localhost/api/data", &websocket.DialOptions{
		HTTPClient:      unixHTTPClient(c.Socket),
		Subprotocols:    []string{TerminalSubprotocol},
		CompressionMode: websocket.CompressionDisabled,
	})
	if err != nil {
		return nil, fmt.Errorf("opening data connection: %w", err)
	}
	ws.SetReadLimit(1 << 20)

	hello := append([]byte{0x01}, ticket...)
	if err := ws.Write(ctx, websocket.MessageBinary, hello); err != nil {
		ws.CloseNow()
		return nil, err
	}
	_, msg, err := ws.Read(ctx)
	if err != nil {
		ws.CloseNow()
		return nil, fmt.Errorf("data handshake: %w", err)
	}
	switch {
	case len(msg) == 2 && msg[0] == 0x82:
		ws.CloseNow()
		return nil, &RejectError{Reason: msg[1]}
	case len(msg) != 32 || msg[0] != 0x81:
		ws.CloseNow()
		return nil, fmt.Errorf("data handshake: unexpected %d-byte reply", len(msg))
	}
	s := &Stream{
		ws:      ws,
		GraceMs: binary.LittleEndian.Uint32(msg[20:24]),
		Nonce:   binary.LittleEndian.Uint64(msg[24:32]),
	}
	copy(s.token[:], msg[1:17])
	return s, nil
}

// Read returns the next chunk of the stream. Chunk boundaries carry no
// meaning.
func (s *Stream) Read(ctx context.Context) ([]byte, error) {
	for {
		typ, msg, err := s.ws.Read(ctx)
		if err != nil {
			return nil, err
		}
		if typ != websocket.MessageBinary {
			continue
		}
		s.received += uint64(len(msg))
		return msg, nil
	}
}

// Close ends the stream. A normal close tells the server the stream is done.
func (s *Stream) Close() error {
	return s.ws.Close(websocket.StatusNormalClosure, "")
}
