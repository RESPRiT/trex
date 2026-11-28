package client

import (
	"encoding/json"
	"errors"
	"log"
	"strings"

	"github.com/RESPRiT/trex/internal/render"
	"github.com/RESPRiT/trex/internal/rex"
)

// ---- #17: automatic window names ----
//
// A window without a label of its own is called after the foreground
// process of its focused pane, as tmux's automatic-rename does. The
// names come from the terminal: one process call for a focused block
// trex doesn't know yet, and then its process_changed events, which the
// server sends for every terminal block of the session, shown or not.
//
// Replies and events, newest wins. A process reply carries no
// generation, so an event that arrives while a block's call is out
// makes its reply count for nothing (procEntry.evSince): the server
// sends an event for every change it sees, so the events alone bring
// the name up to date. A new connection may have missed events, so it
// marks every name stale, to be asked again for each focused block
// (procMap); a stale name stays shown until its answer comes. A refused
// call is logged, never shown, and not repeated until a new connection,
// a dropped event for the block, or a null event for it and then a view;
// one that timed out, or that the connection lost, is asked again at the
// next view or connection. Nothing here claims, sizes, or shows a
// message, and nothing polls: at most one call is out per block, only
// for focused blocks of windows without a label of their own (and for a
// block whose event the server dropped), and an event costs no call and
// at most a redraw, which the frame timer paces.

// processMethod is the terminal's method that names its processes.
const processMethod = "com.superlogical.terminal.process"

// isDefaultWindowLabel reports whether w's label is the one Rex gives a
// window that wasn't given one: "Window " and the last 8 characters of
// the window's ID, exactly, case included (Rex's IDs end in lowercase
// hex, and so does the label it makes from them: "window:…c55dd4de2287"
// is "Window d4de2287"). It is a heuristic: the view doesn't say whether
// a label is a default, so a window someone labeled that way by hand
// counts as unlabeled too, and gets an automatic name.
func isDefaultWindowLabel(w *rex.Window) bool {
	id := w.WindowID
	return len(id) >= 8 && w.Label == "Window "+id[len(id)-8:]
}

// hasOwnLabel reports whether w was given a label: one, and not Rex's
// default (isDefaultWindowLabel). Such a window gets no automatic name.
func hasOwnLabel(w *rex.Window) bool {
	return w.Label != "" && !isDefaultWindowLabel(w)
}

// windowLabel is what the status line and the title call w: its label,
// unless it is Rex's default (isDefaultWindowLabel); else the foreground
// process of its focused pane, if trex knows it and it isn't blank; else
// the focused block's label, as "shell"; else its label, even the
// default; else "window". A process name is filtered as a title is
// (render.TitleText, in procInfo.label) when it is stored, so no control,
// bidirectional or invisible character of a program's name reaches the
// status line or the title; labels come from Rex, which refuses control
// characters in them. On the way out the status line still shows any
// control character as ^X, and render.Title filters the whole title.
func (c *Client) windowLabel(w *rex.Window) string {
	if hasOwnLabel(w) {
		return w.Label
	}
	if n := c.procName(w.FocusedBlockID); c.autoRename() && strings.TrimSpace(n) != "" {
		return n
	}
	if b := focusedBlock(w); b != nil && b.Label != "" {
		return b.Label
	}
	if w.Label != "" {
		return w.Label
	}
	return "window"
}

// focusedBlock returns w's focused block, or nil.
func focusedBlock(w *rex.Window) *rex.Block {
	for li := range w.Layers {
		bs := w.Layers[li].Blocks
		for bi := range bs {
			if bs[bi].BlockID == w.FocusedBlockID {
				return &bs[bi]
			}
		}
	}
	return nil
}

// procCache is a session state's foreground process names, by block.
type procCache struct {
	// gen is the connection (Client.gen) the entries are current for.
	gen    uint64
	blocks map[string]*procEntry
	// asks numbers the process calls, so a reply finds its own.
	asks uint64
}

// procEntry is what trex knows of one block's foreground process.
type procEntry struct {
	name    string // its name; "" while unknown, or if there is none
	ask     uint64 // the process call out, 0 for none
	evSince bool   // an event came since ask was sent: its reply counts for nothing
	again   bool   // ask again once ask is answered: an event was dropped
	stale   bool   // from an older connection, or its call was lost: ask again
}

// procInfo is a process as the terminal describes it, in a process
// reply's foreground or a process_changed event's.
type procInfo struct {
	Name  string `json:"name"`
	Argv0 string `json:"argv0"`
}

// argv0Limit is where the server cuts a process's argv0, in bytes
// (terminal.process: "cut to 256 bytes").
const argv0Limit = 256

// label is p's name as tmux's automatic-rename shows it (tmux's
// parse_window_name, on the process's argv[0]): argv0 filtered as a
// title is (render.TitleText: no control, bidirectional or invisible
// characters, at most render.MaxTitle bytes), less any leading '-' and
// spaces, cut at the first space, then its last path element. Filtering
// comes first so that no invisible character can hide a space or a '/'
// from the cut. So a login shell's "-zsh" is "zsh", "python3" running a
// script is "python3", a "#!/bin/sh" script is "sh", "exec -a fakename
// sleep" is "fakename", and "./mysleep" is "mysleep" (tmux takes the
// last element only of an absolute path, and would show "./mysleep").
// Unlike tmux, a leading '"' or "exec " isn't special. An argv0 of
// argv0Limit bytes or more with no space was cut by the server partway
// through its path, so its last element is a fragment: it is skipped.
// If argv0 is missing, skipped, or leaves nothing, name (the
// executable's file name, or the system's own name for the process),
// filtered the same way, spaces trimmed. "" for nil, or if both leave
// nothing. Not cut beyond TitleText's limit.
func (p *procInfo) label() string {
	if p == nil {
		return ""
	}
	s := strings.TrimLeft(render.TitleText(p.Argv0), "- ")
	if i := strings.IndexByte(s, ' '); i >= 0 {
		s = s[:i]
	} else if len(p.Argv0) >= argv0Limit {
		s = ""
	}
	if s = s[strings.LastIndexByte(s, '/')+1:]; s != "" {
		return s
	}
	return strings.TrimSpace(render.TitleText(p.Name))
}

// processReply is the part of the terminal's process reply trex reads.
type processReply struct {
	Foreground *procInfo `json:"foreground"`
}

// procMap returns the session state's names, first marking them all
// stale if they came on an older connection than the one installed (one
// that dropped in between may have missed events). While there is no
// connection it leaves them: the status line keeps showing them.
func (c *Client) procMap() map[string]*procEntry {
	p := &c.procs
	if p.blocks == nil {
		p.blocks = map[string]*procEntry{}
	}
	if c.online() && p.gen != c.gen {
		p.gen = c.gen
		for _, e := range p.blocks {
			*e = procEntry{name: e.name, stale: true}
		}
	}
	return p.blocks
}

// procName is block's foreground process name, "" if unknown.
func (c *Client) procName(block string) string {
	if e := c.procs.blocks[block]; e != nil {
		return e.name
	}
	return ""
}

// settleProcs forgets the names of blocks gone from the view, and asks
// for the name of each window's focused block that is a terminal's, if
// the window has no label of its own and trex doesn't know the name (or
// knows it from an older connection) and isn't already asking.
// applyView calls it, so focus that moves to a pane not yet known asks
// then.
func (c *Client) settleProcs() {
	m := c.procMap()
	if len(m) > 0 {
		live := map[string]bool{}
		for _, w := range c.view.Windows {
			for _, l := range w.Layers {
				for _, b := range l.Blocks {
					live[b.BlockID] = true
				}
			}
		}
		for id := range m {
			if !live[id] {
				delete(m, id)
			}
		}
	}
	if !c.online() {
		return
	}
	for i := range c.view.Windows {
		w := &c.view.Windows[i]
		if hasOwnLabel(w) {
			continue
		}
		b := focusedBlock(w)
		if b == nil || b.CreatorName != terminalCreator {
			continue
		}
		if e := m[b.BlockID]; e == nil || e.stale && e.ask == 0 {
			c.askProc(b.BlockID)
		}
	}
}

// askProc sends a process call for block, or, if one is out already,
// asks again once it is answered. The call is a request: not a command
// of the user's, so a failure is logged, never shown, and a lost one
// isn't counted as a command that may not have run.
func (c *Client) askProc(block string) {
	m := c.procMap()
	e := m[block]
	if e == nil {
		e = &procEntry{}
		m[block] = e
	}
	if e.ask != 0 {
		e.again = true
		return
	}
	c.procs.asks++
	tok := c.procs.asks
	e.ask, e.evSince, e.again, e.stale = tok, false, false, false
	request(c, processMethod, map[string]any{
		"session_id": c.session,
		"block_id":   block,
		"args":       map[string]any{},
	}, func(rep processReply, err error) { c.procAnswered(block, tok, rep, err) })
}

// procAnswered takes the reply to process call tok for block, if it is
// still the call out for it: unless an event came meanwhile, its name is
// block's; a reply naming no process (null), like a null event, keeps a
// known name and settles, and with none marks the block stale, so the
// next view asks once if the block is focused. A refusal
// (*rex.APIError: not a terminal, say) forgets the name, unless an event
// came meanwhile, and settles: the block is asked again only on a new
// connection, a dropped event for it, or a view after a null event for
// it (see processChanged). A call the connection lost is asked again on
// the next one; any other failure (a timeout) keeps the name and marks it
// stale, so the next view asks again if the block is focused: at most one
// call per view.
func (c *Client) procAnswered(block string, tok uint64, rep processReply, err error) {
	e := c.procMap()[block]
	if e == nil || e.ask != tok {
		return
	}
	e.ask = 0
	switch {
	case errors.Is(err, rex.ErrConnLost) || errors.Is(err, errConnReplaced):
		log.Printf("process %q: %q: asking again once reconnected", block, err.Error())
		e.stale = true
		return
	case errors.As(err, new(*rex.APIError)):
		log.Printf("process %q: %q", block, err.Error())
		if !e.evSince {
			e.name = ""
		}
	case err != nil:
		log.Printf("process %q: %q: asking again at the next view", block, err.Error())
		e.stale = true
	case e.evSince:
	case rep.Foreground != nil:
		e.name = rep.Foreground.label()
	case e.name == "":
		e.stale = true // a null names nothing: ask at the next view, if focused
	}
	if e.again && c.online() {
		c.askProc(block)
	}
}

// processChanged is the terminal's process_changed event: block's
// foreground process is now the one it names. One that names none (null:
// the server couldn't find or read it, as happens now and then while a
// shell loop forks programs) says nothing of the process: it leaves a
// known name as it is, rather than flicker to the block's label, and
// leaves a call out to be answered (its reply still counts); with
// neither, it marks the block stale, so the next view asks once if the
// block is focused. An event never asks itself: a stream of nulls costs
// no call. It sets dirty only if the name changed and the block is some
// window's focused block, the one whose name shows.
func (c *Client) processChanged(block string, raw json.RawMessage) {
	var ev struct {
		Foreground *procInfo `json:"foreground"`
	}
	if err := json.Unmarshal(raw, &ev); err != nil {
		log.Printf("process_changed %q: %q", block, err.Error())
		return
	}
	m := c.procMap()
	e := m[block]
	if e == nil {
		e = &procEntry{}
		m[block] = e
	}
	if ev.Foreground == nil {
		if e.name == "" && e.ask == 0 {
			e.stale = true // ask at the next view, if the block is focused
		}
		return
	}
	if e.ask != 0 {
		e.evSince = true
	}
	e.stale = false
	name := ev.Foreground.label()
	if name == e.name {
		return
	}
	e.name = name
	for i := range c.view.Windows {
		if c.view.Windows[i].FocusedBlockID == block {
			c.dirty = true
			return
		}
	}
}
