// Package pane mirrors one Rex terminal block in a local libghostty
// terminal. It consumes the block's rex.data.terminal.v1 stream: a Ghostty
// snapshot, then raw VT output with Rex's own APC messages interleaved.
package pane

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"go.mitchellh.com/libghostty"
)

// Pane is the local mirror of one terminal block. It is not safe for
// concurrent use; the client's main loop owns it.
type Pane struct {
	BlockID string

	Term   *libghostty.Terminal // nil until the snapshot has been decoded
	Render *libghostty.RenderState

	// Cols and Rows are the terminal size from the latest resize message.
	Cols, Rows int
	// Exited is set when the terminal's program has exited.
	Exited   bool
	ExitCode int

	// HoldSince is when the program began holding its output
	// (synchronized output, mode 2026: a render hold), zero while it
	// holds none. Meanwhile Render keeps the last complete frame, as the
	// hold began, and Feed leaves it alone: the client keeps drawing it,
	// without updating it from Term, until the hold ends or it gives up
	// waiting.
	HoldSince time.Time
	// Captured says the last Feed updated Render, at the start of a hold.
	Captured bool

	apcStart []byte // ESC _ rex1;<nonce>;
	buf      []byte // bytes not yet consumed
	snapDone bool
}

// defaultCursor is the cursor style a mirror gives a program that set
// none (or reset it with DECSCUSR 0): a hollow block, which no DECSCUSR
// selects, so the renderer can tell it apart and leave the outer
// terminal's own cursor style (render.shape).
var defaultCursor = libghostty.CursorStyleBlockHollow

const apcEnd = "\x1b\\"

// New returns a pane for a stream whose WELCOME carried nonce.
func New(blockID string, nonce uint64) (*Pane, error) {
	rs, err := libghostty.NewRenderState()
	if err != nil {
		return nil, err
	}
	return &Pane{
		BlockID:  blockID,
		Render:   rs,
		apcStart: []byte("\x1b_rex1;" + strconv.FormatUint(nonce, 10) + ";"),
	}, nil
}

// Close frees the pane's libghostty resources.
func (p *Pane) Close() {
	if p.Term != nil {
		p.Term.Close()
	}
	p.Render.Close()
}

// Ready reports whether the snapshot has been decoded.
func (p *Pane) Ready() bool { return p.Term != nil }

// renderHold is the terminal's render hold callback (see
// libghostty.RenderHoldFunc): at a hold's start, the terminal holds the
// last complete frame, so Render takes it.
func (p *Pane) renderHold(t *libghostty.Terminal, held bool) {
	if !held {
		p.HoldSince = time.Time{}
		return
	}
	if err := p.Render.Update(t); err != nil {
		// Nothing was captured: show the output as it comes, unheld.
		p.HoldSince = time.Time{}
		return
	}
	p.HoldSince, p.Captured = time.Now(), true
}

// Feed consumes the next chunk of the stream.
func (p *Pane) Feed(chunk []byte) error {
	p.Captured = false
	p.buf = append(p.buf, chunk...)
	if !p.snapDone {
		// The first Rex message (a resize) comes right after the snapshot,
		// so everything before it is the snapshot.
		i := bytes.Index(p.buf, p.apcStart)
		if i < 0 {
			return nil
		}
		if err := p.decodeSnapshot(p.buf[:i]); err != nil {
			return err
		}
		p.snapDone = true
		p.buf = p.buf[i:]
	}
	return p.consume()
}

func (p *Pane) decodeSnapshot(snap []byte) error {
	dec, err := libghostty.NewSnapshotDecoderBytesCopy(snap)
	if err != nil {
		return fmt.Errorf("snapshot decoder: %w", err)
	}
	defer dec.Close()
	// Keep tracking the parser's unfinished input, so the terminal can be
	// snapshotted (Clone) when output stops mid-sequence, as any chunk can.
	if err := dec.SetRetainContinuation(true); err != nil {
		return fmt.Errorf("snapshot decoder: %w", err)
	}
	term, err := dec.Decode()
	if err != nil {
		return fmt.Errorf("decoding snapshot (%d bytes): %w", len(snap), err)
	}
	p.Term = term
	// The snapshot says whether the program set a cursor style; a
	// default changes only the style of a cursor that follows it.
	if err := term.SetDefaultCursorStyle(&defaultCursor); err != nil {
		return fmt.Errorf("cursor style: %w", err)
	}
	term.SetEffectRenderHold(p.renderHold)
	if held, err := term.Mode(libghostty.ModeSynchronizedOutput); err == nil && held {
		// A snapshot taken during a hold: what it shows is all there
		// is, so it is the frame held until the hold ends; but the
		// resize message every stream sends next ends it at once, as
		// any resize does (libghostty's Resize).
		p.renderHold(term, true)
	}
	if c, err := term.Cols(); err == nil {
		p.Cols = int(c)
	}
	if r, err := term.Rows(); err == nil {
		p.Rows = int(r)
	}
	return nil
}

// ErrMidSequence is Clone's error when the terminal is inside an escape
// sequence longer than the continuation it keeps (an unterminated OSC, say),
// so it can't be snapshotted until the sequence ends.
var ErrMidSequence = errors.New("pane is mid-sequence; try again")

// TODO: during a render hold (HoldSince) the copy is of the terminal as
// the program has left it so far, not of the frame the pane shows, so
// copy mode entered mid-update starts on the partial update. Repro: a
// program that holds its output for a second, prefix [ inside it.
//
// Clone returns an independent copy of the terminal, history included,
// for a view that must not change as output arrives (copy mode). Its
// scrollback is stored compressed. The caller closes it.
func (p *Pane) Clone() (*libghostty.Terminal, error) {
	if p.Term == nil {
		return nil, errors.New("pane not ready")
	}
	snap, err := p.Term.Snapshot()
	if errors.Is(err, libghostty.ErrInvalidValue) {
		if g, _ := p.Term.VTGround(); !g {
			return nil, ErrMidSequence
		}
	}
	if err != nil {
		return nil, fmt.Errorf("snapshot: %w", err)
	}
	dec, err := libghostty.NewSnapshotDecoderBytes(snap)
	if err != nil {
		return nil, fmt.Errorf("snapshot decoder: %w", err)
	}
	defer dec.Close()
	if err := dec.SetCompressHistory(true); err != nil {
		return nil, fmt.Errorf("snapshot decoder: %w", err)
	}
	t, err := dec.Decode()
	if err != nil {
		return nil, fmt.Errorf("decoding snapshot: %w", err)
	}
	return t, nil
}

// consume feeds program output to the terminal and applies Rex messages,
// holding back any trailing bytes that might begin a Rex message.
func (p *Pane) consume() error {
	for len(p.buf) > 0 {
		i := bytes.Index(p.buf, p.apcStart)
		if i < 0 {
			keep := partialPrefix(p.buf, p.apcStart)
			p.Term.VTWrite(p.buf[:len(p.buf)-keep])
			p.buf = p.buf[len(p.buf)-keep:]
			if keep > 0 {
				p.buf = append([]byte(nil), p.buf...)
			}
			return nil
		}
		if i > 0 {
			p.Term.VTWrite(p.buf[:i])
			p.buf = p.buf[i:]
		}
		end := bytes.Index(p.buf, []byte(apcEnd))
		if end < 0 {
			p.buf = append([]byte(nil), p.buf...)
			return nil // wait for the rest of the message
		}
		p.handleMessage(p.buf[len(p.apcStart):end])
		p.buf = p.buf[end+len(apcEnd):]
	}
	return nil
}

// partialPrefix returns the length of the longest suffix of b that is a
// proper prefix of prefix.
func partialPrefix(b, prefix []byte) int {
	n := min(len(b), len(prefix)-1)
	for k := n; k > 0; k-- {
		if bytes.Equal(b[len(b)-k:], prefix[:k]) {
			return k
		}
	}
	return 0
}

func (p *Pane) handleMessage(data []byte) {
	var m struct {
		Type     string `json:"type"`
		Cols     int    `json:"cols"`
		Rows     int    `json:"rows"`
		CellW    uint32 `json:"cell_width_px"`
		CellH    uint32 `json:"cell_height_px"`
		ExitCode int    `json:"exit_code"`
	}
	if json.Unmarshal(data, &m) != nil {
		return
	}
	switch m.Type {
	case "resize":
		if m.Cols > 0 && m.Rows > 0 {
			p.Cols, p.Rows = m.Cols, m.Rows
			_ = p.Term.Resize(uint16(m.Cols), uint16(m.Rows), m.CellW, m.CellH)
		}
	case "child_exited":
		p.Exited, p.ExitCode = true, m.ExitCode
	}
	// "theme" is ignored: trex draws with the outer terminal's own colors.
}
