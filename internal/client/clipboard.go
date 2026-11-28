package client

import (
	"encoding/base64"
	"fmt"
	"log"

	"github.com/RESPRiT/trex/internal/render"
)

// maxOSCPayload is the most an OSC 52 may carry between ESC ] and its
// terminator ("52;", the selection, ";" and the base64). An outer tmux
// keeps an OSC in a buffer of its input-buffer-size (1 MiB by default)
// and discards the sequence once it would need more: at 1,048,575 bytes
// (input_input in tmux 3.8's input.c). Other terminals have their own
// limits. 16 bytes less leaves a margin. The write also blocks the loop,
// so a bigger one could stall it over a slow link. A variable for tests.
var maxOSCPayload = 1<<20 - 16

// ClipboardTooLargeError is setClipboard's refusal of data whose OSC 52
// would pass maxOSCPayload. Size is the data's length, Limit the longest
// that would fit, both in bytes of text.
type ClipboardTooLargeError struct {
	Size, Limit int
}

func (e *ClipboardTooLargeError) Error() string {
	size, limit := byteSize(e.Size), byteSize(e.Limit)
	if size == limit {
		size, limit = fmt.Sprintf("%d bytes", e.Size), fmt.Sprintf("%d bytes", e.Limit)
	}
	return "clipboard text too large: " + size + " (limit " + limit + ")"
}

// clipboardLimit is the most text an OSC 52 with selection sel can carry.
func clipboardLimit(sel string) int {
	b64 := maxOSCPayload - len("52;;") - len(sel)
	return max(0, b64/4*3)
}

// clipboardSeq is the OSC 52 that sets the outer terminal's selection sel
// ("" for its default, as tmux sends; see render.OSC52) to data, or nil
// for empty data. Data whose sequence would be too long for terminals to
// take is refused with a *ClipboardTooLargeError, never cut short; a
// selection parameter other than characters from cpqs01234567 comes back
// as render.ErrBadSelection.
func clipboardSeq(sel string, data []byte) ([]byte, error) {
	if len(data) == 0 {
		return nil, nil
	}
	if limit := clipboardLimit(sel); len(data) > limit {
		return nil, &ClipboardTooLargeError{Size: len(data), Limit: limit}
	}
	return render.OSC52(sel, data)
}

// setClipboard sets the outer terminal's selection sel to data with OSC
// 52 (clipboardSeq), now. It is the one way the user's copies reach the
// outer terminal; programs' go through the outbox (queueClipboard), and a
// user's copy supersedes every program copy queued or being read, which
// is older (supersedeProgramCopies). Empty data sends nothing. Refusals
// are clipboardSeq's; a write error is wrapped, and the next frame is
// drawn in full, as the failed write may have left part of the sequence
// on the terminal. The write blocks the loop until the terminal accepts
// it. It shows nothing itself: the caller says what failed. On the loop
// only.
func (c *Client) setClipboard(sel string, data []byte) error {
	if c.clipboardMode() == "off" {
		log.Printf("clipboard: copy not sent: set-clipboard is off")
		return nil
	}
	seq, err := clipboardSeq(sel, data)
	if err != nil || seq == nil {
		return err
	}
	c.supersedeProgramCopies()
	if err := c.r.Send(seq); err != nil {
		c.r.Invalidate()
		return fmt.Errorf("writing the clipboard: %w", err)
	}
	return nil
}

// osc52Len is the length of data's OSC 52 payload with selection sel.
func osc52Len(sel string, data []byte) int {
	return len("52;;") + len(sel) + base64.StdEncoding.EncodedLen(len(data))
}

// byteSize is n bytes for people, rounded: 512 bytes, 803 KiB, 2.5 MiB.
func byteSize(n int) string {
	switch {
	case n < 1<<10:
		return fmt.Sprintf("%d bytes", n)
	case n < 1<<20:
		return fmt.Sprintf("%.0f KiB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	}
}
