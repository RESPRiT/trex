package client

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/RESPRiT/trex/internal/rex"
)

// Passthrough: what programs in panes ask of the outer terminal, which
// trex forwards out of band, between frames. Each kind has one slot in the
// outbox; draw flushes it (flushOOB).

// outKind is a kind of out-of-band sequence, in the order flushOOB sends
// them.
type outKind uint8

const (
	outClipboard outKind = iota // OSC 52 from a program's copy (#30)
	outTitle                    // the outer terminal's title (#31)
	outBell                     // a bell (#32)
	numOutKinds
)

func (k outKind) String() string {
	switch k {
	case outClipboard:
		return "clipboard"
	case outTitle:
		return "title"
	case outBell:
		return "bell"
	}
	return fmt.Sprintf("kind %d", uint8(k))
}

// outbox holds the out-of-band sequences waiting for the next frame: one
// per kind, the newest put. It is the loop's alone.
//
// Latest wins, and never becomes never: a slot that keeps being replaced
// is still sent at the first frame at or after its notBefore, and a
// newer put never moves notBefore later. However often a program asks,
// each kind costs at most one Send per frame and one sequence of memory.
//
// Once closed (see closeOutbox), it holds nothing and takes nothing, so
// nothing reaches the outer terminal after it is restored.
type outbox struct {
	seq       [numOutKinds][]byte
	notBefore [numOutKinds]time.Time
	// sent is when each kind was last sent, for pacing.
	sent [numOutKinds]time.Time
	// timer sets dirty at timerAt, the earliest notBefore that a frame
	// found still in the future; nil when none is armed.
	timer   *timer
	timerAt time.Time
	closed  bool
}

// put queues seq as kind k's next sequence, replacing any queued, to be
// sent at the first frame at or after notBefore (or the queued one's, if
// that is earlier). It does nothing once the outbox is closed.
func (o *outbox) put(k outKind, seq []byte, notBefore time.Time) {
	if o.closed {
		return
	}
	if o.seq[k] != nil && o.notBefore[k].Before(notBefore) {
		notBefore = o.notBefore[k]
	}
	o.seq[k], o.notBefore[k] = seq, notBefore
}

// drop forgets kind k's queued sequence, if any.
func (o *outbox) drop(k outKind) {
	o.seq[k], o.notBefore[k] = nil, time.Time{}
}

// closeOutbox discards what the outbox holds and closes it: from then on
// flushOOB sends nothing and put queues nothing. finish calls it first,
// before the terminal is restored.
func (c *Client) closeOutbox() {
	o := &c.oob
	for k := range numOutKinds {
		o.drop(k)
	}
	o.timer.Stop()
	o.timer = nil
	o.closed = true
}

// flushOOB sends the queued sequences that are due at now, at most one
// per kind, in kind order (clipboard, title, bell), with c.r.Send. draw
// calls it between building a frame and drawing it, so a sequence never
// lands inside a frame. A kind not yet due stays queued, and one timer is
// armed for the earliest of them, which sets dirty so that a frame sends
// it without further input.
//
// A failed Send leaves part of a sequence on the terminal, perhaps, so the
// frame drawn next is drawn in full (Invalidate). If the terminal is gone
// (terminalGone), flushOOB returns the error, and the loop detaches as for
// a failed draw; any other failure is logged, never shown: the user didn't
// ask for it.
func (c *Client) flushOOB(now time.Time) error {
	o := &c.oob
	if o.closed {
		return nil
	}
	var next time.Time
	for k := range numOutKinds {
		seq := o.seq[k]
		if seq == nil {
			continue
		}
		if nb := o.notBefore[k]; now.Before(nb) {
			if next.IsZero() || nb.Before(next) {
				next = nb
			}
			continue
		}
		o.drop(k)
		o.sent[k] = now
		if err := c.r.Send(seq); err != nil {
			c.r.Invalidate()
			if terminalGone(err) {
				return fmt.Errorf("passthrough %v: %w", k, err)
			}
			log.Printf("passthrough %v: %v", k, err)
		}
	}
	if !next.IsZero() {
		c.armOOB(now, next)
	}
	return nil
}

// armOOB arms the outbox's timer to set dirty at due, unless one is
// already armed for then or earlier.
func (c *Client) armOOB(now, due time.Time) {
	o := &c.oob
	if o.timer != nil && !o.timerAt.After(due) {
		return
	}
	o.timer.Stop()
	o.timerAt = due
	o.timer = c.after(due.Sub(now), func() {
		o.timer = nil
		c.dirty = true
	})
}

// ---- #30: clipboard writes from programs ----

// terminalCreator is the block creator whose events trex acts on.
const terminalCreator = "com.superlogical.terminal"

// clipboardInterval is the least time between two program copies sent to
// the outer terminal. A program that copies faster has its copies
// coalesced: the newest is sent once the interval has passed.
const clipboardInterval = 100 * time.Millisecond

// maxClipboardRead is clipboard_read's own cap on max_bytes (960 KiB).
const maxClipboardRead = 983040

// clipboardReadSize is max_bytes for a clipboard_read on a connection
// whose messages may be maxMessage bytes. The server measures max_bytes
// on data once it is encoded as a JSON string, escapes and quotes
// included, and data is the text itself, not base64; so the reply is
// data plus its envelope ({"type":"response","id":…,"payload":{"id":…,
// "total":…,"eof":…}}), well under the 4096 bytes left for it.
func clipboardReadSize(maxMessage int) int {
	return min(maxClipboardRead, maxMessage-4096)
}

// blockEvent is the payload of a block_event.
type blockEvent struct {
	BlockID     string          `json:"block_id"`
	CreatorName string          `json:"creator_name"`
	Name        string          `json:"name"`
	Payload     json.RawMessage `json:"payload"`
}

// handleBlockEvent acts on a block's own event. Only the terminal
// creator's are known; an event naming another creator is skipped, and
// so is one whose name trex doesn't know.
func (c *Client) handleBlockEvent(raw json.RawMessage) {
	var ev blockEvent
	if err := json.Unmarshal(raw, &ev); err != nil {
		log.Printf("block_event: %q", err.Error())
		return
	}
	if ev.CreatorName != "" && ev.CreatorName != terminalCreator {
		return
	}
	switch ev.Name {
	case "clipboard_written":
		c.programClipboard(ev.BlockID, ev.Payload)
	}
}

// handleEventDropped acts on event_dropped, sent in place of an event too
// large to send, which asks the client to "fetch again whatever the
// dropped event would have changed". For the terminal's clipboard_written
// in this session, that is the copy: trex reads the block's newest one
// (id 0), as an event to read (see programClipboard). Others are skipped:
// the view's events are small. The newest copy may be newer than an event
// still on its way, whose older copy is then sent after it (see "Program
// copies, newest wins").
func (c *Client) handleEventDropped(ev rex.Event) {
	var p struct {
		EventType      string `json:"event_type"`
		SessionID      string `json:"session_id"`
		BlockID        string `json:"block_id"`
		CreatorName    string `json:"creator_name"`
		BlockEventName string `json:"block_event_name"`
	}
	if err := json.Unmarshal(ev.Payload, &p); err != nil {
		log.Printf("event_dropped: %q", err.Error())
		return
	}
	sid := p.SessionID
	if sid == "" {
		sid = ev.Session
	}
	if sid != c.session || p.EventType != "block_event" || p.BlockEventName != "clipboard_written" ||
		p.BlockID == "" || p.CreatorName != "" && p.CreatorName != terminalCreator {
		return
	}
	log.Printf("clipboard %q: its event was dropped: reading the newest copy", p.BlockID)
	c.wantClipboard(clipTarget{block: p.BlockID})
}

// clipboardWritten is the terminal's clipboard_written event: a program
// copied text. Text is left out when it is empty or too large for the
// event; then, unless Bytes is zero (the program cleared the clipboard),
// clipboard_read reads copy ID.
type clipboardWritten struct {
	Text  string `json:"text"`
	ID    int64  `json:"id"`
	Bytes int64  `json:"bytes"`
}

// clipboardReadReply is clipboard_read's result.
type clipboardReadReply struct {
	ID    int64  `json:"id"`
	Data  string `json:"data"`
	Total int64  `json:"total"`
	EOF   bool   `json:"eof"`
}

// Program copies, newest wins. Every clipboard_written event is newer than
// every one before it, and a user's copy (setClipboard) is newer than all
// of them. Two promises: the outer terminal never gets a copy older than
// one already sent or queued, and a steady stream of copies still gets
// copies through.
//
// One exception to the first: a read of copy 0 (the newest; see
// handleEventDropped) may bring a copy newer than a clipboard_written
// event still on its way. That event then arrives, supersedes, and its
// older copy is sent after the newer one, until the newer copy's own
// event comes and sends it again. Copy IDs aren't promised to increase,
// so trex can't tell.
//
// A copy settled at once supersedes every older program copy
// (supersedeProgramCopies): the queued one is dropped, the running read's
// result is thrown away, and the pending read is forgotten. Settled at
// once are a user's copy, and every event but one whose text must be
// read: one that carries its text (then queued), a clear, a copy too
// large or of a bad size, one clipboardSeq refuses, and one that doesn't
// decode (none of which queue anything).
//
// An event whose text must be read (no text, a size within the limit; or
// a dropped clipboard_written, see handleEventDropped) supersedes nothing
// yet, since its text isn't in hand: it becomes the pending read,
// replacing an older pending read that never started. A running read is
// left to finish, so that reads complete under a steady stream: at its end
// its text is queued (replacing the queued copy, which is older) and the
// pending read starts. A read that fails otherwise (a refusal, a
// timeout, a reply for another copy, no progress, too many parts, a copy
// past the limit) queues nothing, logs why, and starts the pending read
// too. At most one read is running. A lost connection forgets both reads
// (connLost; also a read that fails because the connection was lost or
// replaced): copies made before it that weren't read yet, or while
// disconnected, are not fetched afterwards. The queued copy stays.
//
// The states, per session state, with the reads in c.clip:
//
//	idle:            no read running, none pending
//	reading:         one read running, none pending
//	reading+pending: one read running, the newest copy to read next
//
//	idle            --event to read-->     reading (it starts)
//	reading         --event to read-->     reading+pending
//	reading+pending --event to read-->     reading+pending (the newer one)
//	reading         --read ends-->         idle (its text queued, if it got it)
//	reading+pending --read ends-->         reading (its text queued, if it got it;
//	                                       the pending one starts)
//	any             --settled at once-->   idle (queued copy dropped, running
//	                                       read's replies thrown away)
//	any             --connection lost-->   idle (reads forgotten; queued copy kept)
//
// A reply for a read that is no longer running (superseded) is thrown
// away; so is one for an older session state (request drops it), whose
// reads went with it. Nothing reaches the terminal after finish: the
// outbox is closed.

// clipState is a session state's program-copy reads (see above).
type clipState struct {
	reading *clipRead
	next    *clipTarget
}

// clipTarget is a copy to read: copy id (0 for the newest) of block.
type clipTarget struct {
	block string
	id    int64
}

// clipRead is a clipboard_read chain: copy id of block, read into buf so
// far in parts replies, each asking for maxBytes, of a copy whose first
// reply said it has total bytes.
type clipRead struct {
	block    string
	id       int64
	buf      []byte
	parts    int
	total    int64
	maxBytes int
}

// maxClipboardParts is the most replies a read of a copy of total bytes
// may take, asking for maxBytes each: a part can be short (it never ends
// partway through a character, and max_bytes counts JSON escapes, up to 6
// bytes for one), plus a few to spare. It bounds what a server can drag
// out with tiny parts.
func maxClipboardParts(total int64, maxBytes int) int {
	return int((total+int64(maxBytes)-1)/int64(maxBytes))*6 + 8
}

// supersedeProgramCopies is a copy settled at once superseding every
// older program copy: the queued one is dropped, and the running and
// pending reads are forgotten, so their replies are thrown away.
func (c *Client) supersedeProgramCopies() {
	c.oob.drop(outClipboard)
	c.clip = clipState{}
}

// forgetClipboardReads forgets the running and pending reads, logging
// which, because why: a lost connection, or no connection to read on. The
// queued copy stays: its text is in hand. A late reply for the running
// read is thrown away (clipboardPart), and starts nothing.
func (c *Client) forgetClipboardReads(why string) {
	if r := c.clip.reading; r != nil {
		log.Printf("clipboard %q: reading copy %d given up: %s", r.block, r.id, why)
	}
	if t := c.clip.next; t != nil {
		log.Printf("clipboard %q: copy %d not read: %s", t.block, t.id, why)
	}
	c.clip = clipState{}
}

// programClipboard forwards a program's copy in block to the outer
// terminal's clipboard, like tmux's set-clipboard on: the text the event
// carries, or else the copy read with clipboard_read, part by part, as
// the rules above say. A clear is not forwarded, nor a copy too large for
// an OSC 52; failures are logged, never shown. Logs name the block and
// sizes, never the text.
//
// The event names no selection, so the copy goes to the terminal's
// default one (""), as copy mode's do.
func (c *Client) programClipboard(block string, raw json.RawMessage) {
	var ev clipboardWritten
	err := json.Unmarshal(raw, &ev)
	limit := clipboardLimit("")
	if err == nil && ev.Text == "" && ev.Bytes > 0 && ev.Bytes <= int64(limit) {
		c.wantClipboard(clipTarget{block: block, id: ev.ID})
		return
	}
	c.supersedeProgramCopies()
	switch {
	case err != nil:
		log.Printf("clipboard %q: %q", block, err.Error())
	case ev.Text != "":
		c.queueClipboard(block, []byte(ev.Text))
	case ev.Bytes == 0:
		// The program cleared its clipboard: the outer one keeps its text.
	case ev.Bytes < 0:
		log.Printf("clipboard %q: copy %d not forwarded: size %d", block, ev.ID, ev.Bytes)
	default:
		log.Printf("clipboard %q: copy %d not forwarded: %v", block, ev.ID,
			&ClipboardTooLargeError{Size: int(min(ev.Bytes, 1<<40)), Limit: limit})
	}
}

// wantClipboard makes t the pending read, and starts it unless a read is
// running.
func (c *Client) wantClipboard(t clipTarget) {
	c.clip.next = &t
	if c.clip.reading == nil {
		c.nextClipboardRead()
	}
}

// nextClipboardRead starts the pending read, if there is one. Without a
// connection it forgets it instead.
func (c *Client) nextClipboardRead() {
	t := c.clip.next
	c.clip.next, c.clip.reading = nil, nil
	if t == nil {
		return
	}
	if !c.online() {
		c.clip.next = t
		c.forgetClipboardReads("not connected")
		return
	}
	r := &clipRead{block: t.block, id: t.id, maxBytes: clipboardReadSize(c.link.MaxMessageBytes())}
	c.clip.reading = r
	c.readClipboard(r)
}

// readClipboard asks for r's next part, from the end of what it has read.
// The reply comes to clipboardPart on the loop. It uses request, a Call:
// a refusal isn't shown as a command's error would be, and a call the
// connection loses isn't counted among the user's lost commands.
func (c *Client) readClipboard(r *clipRead) {
	request(c, "com.superlogical.terminal.clipboard_read", map[string]any{
		"session_id": c.session,
		"block_id":   r.block,
		"args": map[string]any{
			"id":        r.id,
			"offset":    len(r.buf),
			"max_bytes": r.maxBytes,
		},
	}, func(rep clipboardReadReply, err error) { c.clipboardPart(r, rep, err) })
}

// clipboardPart takes a reply to r's clipboard_read, if r is still the
// running read: it reads on until the end, then queues the text. It ends
// the read without queueing, logging why, if the call failed (the
// connection lost it, say: it isn't sent again), if the reply is for
// another copy, if it brought nothing short of the end, if the read takes
// more parts than maxClipboardParts allows, or if the text passes the
// clipboard limit. Either way the pending read starts next, unless the
// connection was lost or replaced: that forgets the pending read too, as
// connLost does, even if this reply reaches the loop before connLost.
func (c *Client) clipboardPart(r *clipRead, rep clipboardReadReply, err error) {
	if r != c.clip.reading {
		return
	}
	if !c.clipboardPartOK(r, rep, err) {
		if errors.Is(err, rex.ErrConnLost) || errors.Is(err, errConnReplaced) {
			c.clip.reading = nil
			c.forgetClipboardReads("the connection was lost")
			return
		}
		c.nextClipboardRead()
		return
	}
	r.id = rep.ID
	r.buf = append(r.buf, rep.Data...)
	if !rep.EOF {
		c.readClipboard(r)
		return
	}
	c.queueClipboard(r.block, r.buf)
	c.nextClipboardRead()
}

// clipboardPartOK reports whether r may take rep and go on, logging why
// not.
func (c *Client) clipboardPartOK(r *clipRead, rep clipboardReadReply, err error) bool {
	limit := clipboardLimit("")
	r.parts++
	if r.parts == 1 {
		r.total = rep.Total
	}
	switch {
	case err != nil:
		if errors.Is(err, errConnReplaced) {
			err = errors.New("the connection was replaced")
		}
		log.Printf("clipboard %q: reading copy %d: %q", r.block, r.id, err.Error())
	case r.id != 0 && rep.ID != r.id:
		log.Printf("clipboard %q: reading copy %d: the reply is for copy %d", r.block, r.id, rep.ID)
	case rep.Data == "" && !rep.EOF:
		log.Printf("clipboard %q: reading copy %d: no progress at %d of %d bytes", r.block, rep.ID, len(r.buf), rep.Total)
	case rep.Total > int64(limit) || len(r.buf)+len(rep.Data) > limit:
		size := max(rep.Total, int64(len(r.buf)+len(rep.Data)))
		log.Printf("clipboard %q: copy %d not forwarded: %v", r.block, rep.ID,
			&ClipboardTooLargeError{Size: int(min(size, 1<<40)), Limit: limit})
	case !rep.EOF && r.parts >= maxClipboardParts(r.total, r.maxBytes):
		log.Printf("clipboard %q: reading copy %d: still not at the end after %d parts (%d of %d bytes)", r.block, rep.ID, r.parts, len(r.buf)+len(rep.Data), r.total)
	default:
		return true
	}
	return false
}

// queueClipboard queues block's program copy data for the outer
// terminal's default selection, paced by clipboardInterval from the last
// program copy sent. Empty data queues nothing; data refused by
// clipboardSeq is logged, never shown.
func (c *Client) queueClipboard(block string, data []byte) {
	seq, err := clipboardSeq("", data)
	if err != nil {
		log.Printf("clipboard %q: not forwarded: %v", block, err)
		return
	}
	if seq == nil {
		return
	}
	o := &c.oob
	o.put(outClipboard, seq, o.sent[outClipboard].Add(clipboardInterval))
	c.dirty = true
}
