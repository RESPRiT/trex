// Parts of this file re-express tmux 3.8's prompt.c: how a single-key
// (-1) and a numeric (-N) prompt read keys, the keys that accept, cancel
// and walk the history, and drawing a control character as ^X. Its
// copyright and permission notice follow.
//
// Copyright (c) 2026 Nicholas Marriott <nicholas.marriott@gmail.com>
//
// Permission to use, copy, modify, and distribute this software for any
// purpose with or without fee is hereby granted, provided that the above
// copyright notice and this permission notice appear in all copies.
//
// THE SOFTWARE IS PROVIDED "AS IS" AND THE AUTHOR DISCLAIMS ALL WARRANTIES
// WITH REGARD TO THIS SOFTWARE INCLUDING ALL IMPLIED WARRANTIES OF
// MERCHANTABILITY AND FITNESS. IN NO EVENT SHALL THE AUTHOR BE LIABLE FOR
// ANY SPECIAL, DIRECT, INDIRECT, OR CONSEQUENTIAL DAMAGES OR ANY DAMAGES
// WHATSOEVER RESULTING FROM LOSS OF MIND, USE, DATA OR PROFITS, WHETHER
// IN AN ACTION OF CONTRACT, NEGLIGENCE OR OTHER TORTIOUS ACTION, ARISING
// OUT OF OR IN CONNECTION WITH THE USE OR PERFORMANCE OF THIS SOFTWARE.

package client

import (
	"strings"

	uv "github.com/charmbracelet/ultraviolet"

	"github.com/RESPRiT/trex/internal/input"
	"github.com/RESPRiT/trex/internal/keys"
	"github.com/RESPRiT/trex/internal/lineedit"
	"github.com/RESPRiT/trex/internal/render"
)

// The prompt: tmux's status-line prompt (status.c, prompt.c), an Overlay
// that edits a line with tmux's emacs keys and hands it to a callback.
// command-prompt (commands_prompt.go) is built on it; so can rename
// (#16), and confirm-before (#20) with Single.
//
// Open one with OpenPrompt. While it is open it takes every event, so the
// prefix and the key tables wait, as in tmux. Enter accepts the line (so
// do C-m and C-j, which tmux's prompt doesn't take), Escape, C-[, C-c or
// C-g cancel it, Up and Down (C-p, C-n) walk the history of its Type, and
// the editing keys are lineedit's. A bracketed paste is typed in up to
// its first control character, even when it comes in pieces (until the
// parser's input.PasteEnd); a run of tabs in it is one space, so words
// stay apart (a Numeric prompt takes its leading digits). A Single
// prompt ignores a paste: it isn't a key press. No
// control character is drawn as it is: each shows as ^X.

// PromptField is one question a prompt asks: its label, drawn before the
// input as given, the input to start with, and a hint drawn faint in
// place of the input while it is empty (as given: make it printable).
type PromptField struct {
	Label       string
	Input       string
	Placeholder string
}

// PromptOptions say what a prompt asks and what to do with the answers.
type PromptOptions struct {
	// Fields are asked in turn, each accepted with Enter; at least one.
	Fields []PromptField
	// Type names the history the prompt keeps (tmux's -T: "command",
	// "search", "target" or "window-target"); "" keeps none.
	Type string
	// Pane, if set, is the block whose last row the prompt is drawn on
	// (tmux's -P), cleared first but not filled with the prompt's style;
	// otherwise it fills the status line. A prompt whose block leaves the
	// window shown is cancelled.
	Pane string
	// Single makes any one key the answer (tmux's -1): its text, or the
	// control character it stands for (Enter is "\r", Escape "\x1b",
	// BSpace "\x7f"). Keys without one, such as the arrows, are ignored.
	Single bool
	// Numeric takes only digits (tmux's -N). Any other key accepts, and
	// then goes on to the key tables as if the prompt weren't there, as
	// in tmux (so a count prompt can end with the key it counts).
	Numeric bool
	// Done is called with an answer for each field once the last is
	// accepted, after the prompt has closed.
	Done func(c *Client, answers []string)
	// Cancel, if set, is called if the prompt closes any other way:
	// cancelled, replaced by another overlay, or the client ending.
	Cancel func(c *Client)
}

// stylePrompt is tmux's default message-style.
var stylePrompt = render.Style{Fg: render.Color{Kind: render.ColorPalette, V: 0}, Bg: render.Color{Kind: render.ColorPalette, V: 3}}

// promptHistories are the prompt histories by type, kept for the session.
type promptHistories map[string]*lineedit.History

// Prompt is the prompt overlay.
type Prompt struct {
	opts    PromptOptions
	field   int // the field being asked
	answers []string
	ed      *lineedit.Editor
	hidx    int  // the position in the history: 0 is the line being typed
	cut     bool // a paste reached a control character: drop its other pieces
	tab     bool // the paste's last piece ended in a tab, typed as a space
	closed  bool // Done or Cancel has run, or is running
}

// OpenPrompt opens a prompt, replacing any overlay, and returns it.
func (c *Client) OpenPrompt(o PromptOptions) *Prompt {
	if len(o.Fields) == 0 {
		o.Fields = []PromptField{{}}
	}
	p := &Prompt{opts: o, ed: lineedit.New(o.Fields[0].Input)}
	c.message = "" // as in tmux, so a message doesn't hide the prompt
	c.setOverlay(p)
	return p
}

// Text returns the input being edited.
func (p *Prompt) Text() string { return p.ed.Text() }

func (c *Client) promptHistory(typ string) *lineedit.History {
	if typ == "" {
		return nil
	}
	if c.history == nil {
		c.history = promptHistories{}
	}
	h := c.history[typ]
	if h == nil {
		h = &lineedit.History{Limit: lineedit.DefaultHistoryLimit}
		c.history[typ] = h
	}
	return h
}

// Event implements Overlay. It takes every event but the key that ends a
// Numeric prompt.
func (p *Prompt) Event(c *Client, ev uv.Event) bool {
	if p.closed {
		return true
	}
	switch e := ev.(type) {
	case input.PasteEnd:
		p.cut, p.tab = false, false // the paste, in however many pieces, is over
	case uv.PasteEvent:
		if !p.opts.Single && !p.cut {
			p.paste(e.Content)
		}
	case uv.KeyPressEvent:
		return !p.key(c, uv.Key(e))
	case uv.MouseEvent:
		// While a prompt is open the mouse does nothing (tmux takes a
		// click on the prompt's own row to move its cursor, which trex
		// doesn't do yet).
	}
	return true
}

// paste types s up to its first control character, a run of tabs as one
// space, or for a Numeric prompt up to its first non-digit. Reaching
// either sets cut.
func (p *Prompt) paste(s string) {
	var b strings.Builder
	for _, r := range s {
		if r == '\t' && !p.opts.Numeric {
			if !p.tab {
				b.WriteByte(' ')
			}
			p.tab = true
			continue
		}
		p.tab = false
		if lineedit.IsControl(r) || p.opts.Numeric && (r < '0' || r > '9') {
			p.cut = true
			break
		}
		b.WriteRune(r)
	}
	if b.Len() > 0 {
		p.ed.Insert(b.String())
	}
}

// keyText is the text a key types: its text if it has no modifier but
// shift and no control character.
func keyText(k uv.Key) string {
	if k.Text == "" || k.Mod&^(uv.ModShift|uv.ModCapsLock|uv.ModNumLock|uv.ModScrollLock) != 0 {
		return ""
	}
	for _, r := range k.Text {
		if lineedit.IsControl(r) {
			return ""
		}
	}
	return k.Text
}

// key handles a key press, and reports whether the key should go on to
// the key tables.
func (p *Prompt) key(c *Client, k uv.Key) (pass bool) {
	name := keys.Name(k)
	switch {
	case p.opts.Single:
		if s := singleKey(k, name); s != "" {
			p.accept(c, s)
		}
		return false
	case p.opts.Numeric:
		if t := keyText(k); len(t) == 1 && t[0] >= '0' && t[0] <= '9' {
			p.ed.Insert(t)
			return false
		}
		// The key goes on only if the prompt is done and nothing else
		// took its place (the template didn't open another overlay).
		p.accept(c, p.ed.Text())
		return p.closed && c.overlay == nil
	}
	switch name {
	case "Enter", "C-j", "C-m":
		// A command line of only spaces runs nothing and isn't kept; a
		// search for spaces is, as in tmux.
		if h := c.promptHistory(p.opts.Type); h != nil && (p.opts.Type != "command" || strings.TrimSpace(p.ed.Text()) != "") {
			h.Add(p.ed.Text())
		}
		p.accept(c, p.ed.Text())
	case "Escape", "M-Escape", "C-[", "C-c", "C-g":
		c.clearOverlay(p)
	case "Up", "C-p":
		if h := c.promptHistory(p.opts.Type); h != nil {
			if s, ok := h.Up(&p.hidx); ok {
				p.ed.Set(s)
			}
		}
	case "Down", "C-n":
		if h := c.promptHistory(p.opts.Type); h != nil {
			p.ed.Set(h.Down(&p.hidx))
		}
	default:
		if !p.ed.Key(name) {
			if t := keyText(k); t != "" {
				p.ed.Insert(t)
			}
		}
	}
	return false
}

// singleKey is what a key answers a Single prompt with, as tmux's -1
// reads it: the character, or for C- with a character its control
// character; "" for a key with no character.
func singleKey(k uv.Key, name string) string {
	switch name {
	case "BSpace":
		return "\x7f"
	case "Enter":
		return "\r"
	case "Tab":
		return "\t"
	case "Escape", "M-Escape":
		return "\x1b"
	case "Space":
		return " "
	}
	if t := keyText(k); t != "" {
		return t
	}
	r := k.Code
	if r <= 0x20 || r >= 0x7f {
		return ""
	}
	if k.Mod&uv.ModCtrl != 0 {
		return string(r & 0x1f)
	}
	return string(r) // tmux drops meta
}

// accept takes s as the answer to the current field, then asks the next
// or closes and calls Done.
func (p *Prompt) accept(c *Client, s string) {
	p.answers = append(p.answers, s)
	if p.field++; p.field < len(p.opts.Fields) {
		p.ed = lineedit.New(p.opts.Fields[p.field].Input)
		p.hidx = 0
		return
	}
	p.closed = true
	c.clearOverlay(p)
	if p.opts.Done != nil {
		p.opts.Done(c, p.answers)
	}
}

// Close implements Overlay: a prompt closed before it is done is
// cancelled.
func (p *Prompt) Close(c *Client) {
	if p.closed {
		return
	}
	p.closed = true
	if p.opts.Cancel != nil {
		p.opts.Cancel(c)
	}
}

// Draw implements Overlay: the label and the input on the prompt's row,
// scrolled to keep the cursor in view, and the cursor in the input. A
// pane's prompt whose pane isn't shown any more is cancelled instead; one
// whose pane's last row isn't wholly in front (a floating layer covers
// part of it) is drawn on the status row, so it never paints over a pane
// in front nor puts the cursor on a cell not its own.
//
// TODO: a prompt on the status row covers the focus alert while it is
// open (keys go to the prompt then, not to a pane).
func (p *Prompt) Draw(c *Client, f *render.Frame) error {
	x0, y, w, fill := 0, c.barRow(), f.W, true
	if p.opts.Pane != "" {
		found := false
		if c.lay != nil {
			for _, lp := range c.lay.Panes {
				if lp.BlockID == p.opts.Pane && lp.Rect.W > 0 && lp.Rect.H > 0 {
					x0, y, w, fill, found = lp.Rect.X, lp.Rect.Y+lp.Rect.H-1, lp.Rect.W, false, true
					break
				}
			}
		}
		if !found {
			c.clearOverlay(p)
			return nil
		}
		if !c.rowInFront(p.opts.Pane, x0, y, w) {
			// Part of the pane's last row is under a floating layer:
			// the prompt goes on the status row, as one without a pane.
			x0, y, w, fill = 0, c.barRow(), f.W, true
		} else {
			// tmux doesn't fill a pane's prompt row with message-style,
			// but it does clear it: the pane's text and highlights
			// don't show.
			f.Fill(x0, y, w, 1, render.Cell{Text: " ", Width: 1})
		}
	}
	if y < 0 || y >= f.H || w <= 0 {
		return nil
	}
	w = min(w, f.W-x0)
	if fill {
		f.Fill(x0, y, w, 1, render.Cell{Text: " ", Width: 1, Style: stylePrompt})
	}
	field := p.opts.Fields[min(p.field, len(p.opts.Fields)-1)]
	x := drawChars(f, x0, y, x0+w, lineedit.Graphemes(field.Label))
	input, col := p.ed.View(x0 + w - x)
	cursor := x + col
	drawChars(f, x, y, x0+w, input)
	if field.Placeholder != "" && p.ed.Text() == "" {
		st := render.Style{Attrs: render.AttrFaint}
		if fill {
			st = stylePrompt
			st.Attrs |= render.AttrFaint
		}
		drawCut(f, x, y, x0+w, field.Placeholder, st)
	}
	f.Cursor = render.Cursor{X: min(cursor, x0+w-1), Y: y, Visible: true}
	return nil
}

// rowInFront reports whether block's pane is in front at each of the w
// cells from (x, y) on.
func (c *Client) rowInFront(block string, x, y, w int) bool {
	for i := x; i < x+w; i++ {
		if !c.inFront(block, i, y) {
			return false
		}
	}
	return true
}

// drawChars draws characters from x in the prompt style, each
// lineedit.CellWidth cells wide (the editor's own widths), stopping at
// end; a control character shows as ^X. It returns the column after the
// last character drawn.
func drawChars(f *render.Frame, x, y, end int, chars []string) int {
	for _, ch := range chars {
		cw := lineedit.CellWidth(ch)
		if x+cw > end {
			return x
		}
		if pic := lineedit.Picture(ch); pic != ch {
			f.Set(x, y, render.Cell{Text: pic[:1], Width: 1, Style: stylePrompt})
			f.Set(x+1, y, render.Cell{Text: pic[1:], Width: 1, Style: stylePrompt})
		} else {
			f.Set(x, y, render.Cell{Text: ch, Width: uint8(cw), Style: stylePrompt})
			for i := 1; i < cw; i++ {
				f.Set(x+i, y, render.Cell{Width: 0, Style: stylePrompt})
			}
		}
		x += cw
	}
	return x
}

// printable is msg with any control character shown as ^X, so a message
// (an error that echoes a key, say) never sends one to the terminal.
func printable(msg string) string { return lineedit.Printable(msg) }
