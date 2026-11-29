package client

import (
	"encoding/json"
	"log"
	"time"

	uv "github.com/charmbracelet/ultraviolet"

	"github.com/RESPRiT/trex/internal/input"
	"github.com/RESPRiT/trex/internal/keys"
	"github.com/RESPRiT/trex/internal/lineedit"
	"github.com/RESPRiT/trex/internal/render"
)

// Rex's Lua prompts (#24): an action from init.lua that calls rex.ui.input
// or rex.ui.pick waits for an answer, and the server asks every connected
// app (trex is one) with a client_prompt_requested event. trex shows the
// question and answers with client.reply on the connection the event
// came on; the first app to answer wins, and the server tells the others
// with client_prompt_ended.
//
// An input prompt is the status-line Prompt: the action's name and the
// prompt's title as its label, the prompt's value as the input to edit,
// its placeholder faint while the input is empty. Enter answers
// {"text": …}; Escape (or anything else that closes it) answers
// {"cancelled": true}. A pick prompt is the Pick list below. A kind trex
// doesn't know is answered not_supported, which takes only trex out.
//
// The prompt closes without an answer when client_prompt_ended comes for
// it, when its timeout_ms passes, and when the connection is replaced or
// lost (the server has then taken trex out of it, and sends nothing). It
// also closes without an answer when trex leaves, so the person can still
// answer on another device.
//
// The server sends a client one prompt at a time, so there is at most one
// (c.luaPrompt). One that comes while another overlay is open (help, the
// command prompt) is held and opens once that overlay closes. Every
// string from the server goes through render.TitleText (rexText).

// luaPromptReq is a client_prompt_requested event's payload.
type luaPromptReq struct {
	CallID string `json:"call_id"`
	Action string `json:"action"`
	Prompt struct {
		Kind        string        `json:"kind"`
		Title       string        `json:"title"`
		Placeholder string        `json:"placeholder"`
		Value       string        `json:"value"`
		Multiple    bool          `json:"multiple"`
		AllowOther  bool          `json:"allow_other"`
		Items       []luaPickItem `json:"items"`
	} `json:"prompt"`
	TimeoutMS int64 `json:"timeout_ms"`
}

// luaPickItem is one item of a pick prompt. Its icon isn't shown.
type luaPickItem struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Subtitle string `json:"subtitle"`
	Detail   string `json:"detail"`
	Selected bool   `json:"selected"`
}

// luaPrompt is the prompt being shown or held. Loop only.
type luaPrompt struct {
	req   luaPromptReq
	gen   uint64 // the connection it came on
	timer *timer
	// ov is the overlay showing it, nil while it is held. Only that
	// overlay's Close answers cancelled, so handing over from the pick
	// list to the text prompt (allow_other) doesn't.
	ov Overlay
}

// luaPromptMaxTimeout bounds the client's own timer: the server allows
// an hour.
const luaPromptMaxTimeout = 2 * time.Hour

func (c *Client) handlePromptRequested(raw json.RawMessage) {
	var req luaPromptReq
	if err := json.Unmarshal(raw, &req); err != nil || req.CallID == "" {
		log.Printf("client_prompt_requested: bad payload: %v", err)
		return
	}
	switch {
	case req.Prompt.Kind != "input" && req.Prompt.Kind != "pick":
		log.Printf("client_prompt_requested: kind %q not supported", req.Prompt.Kind)
		c.replyPrompt(req.CallID, nil, "not_supported", "trex can't show a prompt of kind "+rexText(req.Prompt.Kind))
		return
	case c.luaPrompt != nil:
		// The server doesn't send a second while one is open.
		// TODO: this answers it not_supported rather than queueing it.
		c.replyPrompt(req.CallID, nil, "not_supported", "trex is already showing a prompt")
		return
	}
	lp := &luaPrompt{req: req, gen: c.gen}
	c.luaPrompt = lp
	if req.TimeoutMS > 0 {
		d := min(time.Duration(req.TimeoutMS)*time.Millisecond, luaPromptMaxTimeout)
		lp.timer = c.after(d, func() {
			log.Printf("Lua prompt %s: timed out", req.CallID)
			c.dropLuaPrompt(lp, "timed out")
		})
	}
	c.showLuaPrompt()
}

func (c *Client) handlePromptEnded(raw json.RawMessage) {
	var p struct {
		CallID string `json:"call_id"`
		Reason string `json:"reason"`
	}
	if json.Unmarshal(raw, &p) != nil {
		return
	}
	if lp := c.luaPrompt; lp != nil && lp.req.CallID == p.CallID {
		log.Printf("Lua prompt %s ended: %s", p.CallID, p.Reason)
		why := "ended"
		switch p.Reason {
		case "answered":
			why = "answered elsewhere"
		case "timeout":
			why = "timed out"
		case "cancelled":
			why = "cancelled"
		}
		c.dropLuaPrompt(lp, why)
	}
}

// showLuaPrompt opens the held prompt, if there is one and no other
// overlay is open.
func (c *Client) showLuaPrompt() {
	lp := c.luaPrompt
	if lp == nil || lp.ov != nil || c.overlay != nil {
		return
	}
	if lp.req.Prompt.Kind == "pick" {
		pk := newPick(c, lp)
		lp.ov = pk
		c.setOverlay(pk)
		return
	}
	c.openLuaInput(lp, lp.req.Prompt.Value, lp.req.Prompt.Placeholder)
}

// overlayClosed is called once no overlay is open: the held prompt
// opens on the next turn of the loop, unless something else opened an
// overlay by then (a prompt's Done that runs a command, say).
//
// TODO: a held prompt gives no sign that it is waiting.
//
// TODO: a prompt held behind the command prompt (:) clears, as it opens,
// the message of the command that closed it (OpenPrompt clears messages).
func (c *Client) overlayClosed() {
	if lp := c.luaPrompt; lp != nil && lp.ov == nil {
		c.post(func() {
			if c.luaPrompt == lp {
				c.showLuaPrompt()
			}
		})
	}
}

// openLuaInput shows lp as the status-line prompt, starting with value:
// an input prompt, or a pick prompt's own text (allow_other). The value
// goes in as the server sent it, so Enter on it unedited answers it
// unchanged: the prompt draws a control character as ^X, and the
// renderer drops what is unsafe in a cell (render.appendCellText), such
// as a bidirectional override.
//
// TODO: a long action name and title can fill the status row on a
// narrow terminal and hide the input; the label isn't cut.
//
// TODO: the prompt's confirm (the label of the control that submits) is
// unused: Enter submits.
func (c *Client) openLuaInput(lp *luaPrompt, value, placeholder string) {
	lp.ov = nil // what showed it, if anything, closes without answering
	var p *Prompt
	p = c.OpenPrompt(PromptOptions{
		Fields: []PromptField{{
			Label:       luaPromptLabel(c, lp) + " ",
			Input:       value,
			Placeholder: rexText(placeholder),
		}},
		Done: func(c *Client, answers []string) {
			if c.luaPrompt == lp {
				c.answerLuaPrompt(lp, map[string]any{"text": answers[0]})
			}
		},
		Cancel: func(c *Client) {
			if c.luaPrompt == lp && lp.ov == Overlay(p) {
				c.answerLuaPrompt(lp, map[string]any{"cancelled": true})
			}
		},
	})
	lp.ov = p
}

// luaPromptLabel is what names a prompt: the action that asks, then the
// prompt's title.
func luaPromptLabel(c *Client, lp *luaPrompt) string {
	title := rexText(lp.req.Prompt.Title)
	if name := c.luaActionName(lp.req.Action); name != "" {
		return "(" + name + ") " + title
	}
	return title
}

// luaActionName is how a prompt names the action that asks: its name as
// rex.action defined it, made safe to draw.
//
// TODO: the title client.keymap lists for it would read better; the
// keymap fetch (keymap.go) keeps only which actions are Lua's.
func (c *Client) luaActionName(action string) string { return rexText(action) }

// answerLuaPrompt answers lp with result and forgets it. The overlay
// showing it has closed or is closing.
func (c *Client) answerLuaPrompt(lp *luaPrompt, result any) {
	c.forgetLuaPrompt(lp)
	if c.gen != lp.gen {
		return // the server took trex out of it with the old connection
	}
	c.replyPrompt(lp.req.CallID, result, "", "")
}

// replyPrompt sends client.reply with result, or with an error of code.
// A refusal comes back on AsyncErrs (handleAsyncErr): not_found, for a
// prompt that ended just before, is only logged.
//
// TODO: a reply the server refuses as bad_request leaves its prompt open
// on the server, which trex has already closed; it then waits out its
// timeout unless another app answers.
func (c *Client) replyPrompt(callID string, result any, code, msg string) {
	args := map[string]any{"call_id": callID}
	if code != "" {
		args["error"] = map[string]any{"code": code, "message": msg}
	} else {
		args["result"] = result
	}
	c.link.Go("client.reply", args)
}

// dropLuaPrompt closes lp without answering it, shown or held. If why is
// set, a message says why, after the prompt's label, so that keys typed
// next don't go to the pane unexplained.
func (c *Client) dropLuaPrompt(lp *luaPrompt, why string) {
	if c.luaPrompt != lp {
		return
	}
	ov := lp.ov
	c.forgetLuaPrompt(lp)
	c.clearOverlay(ov)
	if why != "" {
		c.flash(luaPromptLabel(c, lp) + ": " + why)
	}
}

// forgetLuaPrompt makes lp no longer the prompt, so its overlay's Close
// doesn't answer it.
func (c *Client) forgetLuaPrompt(lp *luaPrompt) {
	lp.timer.Stop()
	lp.ov = nil
	if c.luaPrompt == lp {
		c.luaPrompt = nil
	}
}

// luaPromptConnChanged closes the prompt without answering if it came on
// a connection other than the current one (setLink).
func (c *Client) luaPromptConnChanged() {
	if lp := c.luaPrompt; lp != nil && lp.gen != c.gen {
		c.dropLuaPrompt(lp, "")
	}
}

// Pick is the overlay of a Lua pick prompt: the label as a heading, then
// the items, one per row, over every row but the status line, with the
// chosen row shown inverse. With multiple, each item has a box, Space
// ticks it, and Enter answers the ticked items' ids in the order listed;
// otherwise Enter answers the chosen item's. With allow_other, a last
// row, other…, opens the status-line prompt for the person's own text.
// The pager keys (pagerStep) and the wheel move the chosen row; Escape,
// C-c, C-g and q cancel. It takes every key, the prefix too, as the
// status-line prompt does, and ignores pastes and clicks.
//
// TODO: no typing to filter the items; a long list is walked with the
// pager keys.
//
// TODO: a long list shows no position ([n/N], as help does).
type Pick struct {
	lp      *luaPrompt
	label   string
	items   []luaPickItem // made safe to draw
	ticked  []bool
	other   bool // a last row for the person's own text
	sel     int
	top     int // the first item row shown
	closing bool
}

func newPick(c *Client, lp *luaPrompt) *Pick {
	p := &Pick{lp: lp, label: luaPromptLabel(c, lp), other: lp.req.Prompt.AllowOther && !lp.req.Prompt.Multiple}
	for _, it := range lp.req.Prompt.Items {
		p.ticked = append(p.ticked, it.Selected && lp.req.Prompt.Multiple)
		it.Title, it.Subtitle, it.Detail = rexText(it.Title), rexText(it.Subtitle), rexText(it.Detail)
		p.items = append(p.items, it)
	}
	return p
}

// count is how many rows can be chosen.
func (p *Pick) count() int {
	if p.other {
		return len(p.items) + 1
	}
	return len(p.items)
}

// itemRows is how many item rows show: all but the heading's.
func (p *Pick) itemRows(c *Client) int { return max(c.listRows()-1, 1) }

// move moves the chosen row by n, within the rows, and scrolls to it.
func (p *Pick) move(c *Client, n int) {
	if p.count() == 0 {
		return
	}
	p.sel = min(max(p.sel+n, 0), p.count()-1)
	p.follow(c)
}

func (p *Pick) follow(c *Client) {
	rows := p.itemRows(c)
	if p.sel < p.top {
		p.top = p.sel
	}
	if p.sel >= p.top+rows {
		p.top = p.sel - rows + 1
	}
	p.top = min(max(p.top, 0), max(p.count()-rows, 0))
}

// Event implements Overlay.
func (p *Pick) Event(c *Client, ev uv.Event) bool {
	switch e := ev.(type) {
	case uv.KeyPressEvent:
		name := keys.Name(uv.Key(e))
		multiple := p.lp.req.Prompt.Multiple
		switch {
		case name == "Enter" || name == "C-m" || name == "C-j":
			p.choose(c)
		case name == "Space" && multiple:
			if p.sel < len(p.items) {
				p.ticked[p.sel] = !p.ticked[p.sel]
			}
		case name == "Escape" || name == "C-c" || name == "C-g" || name == "q":
			c.clearOverlay(p)
		default:
			if n, ok := pagerStep(name, p.itemRows(c)); ok {
				p.move(c, n)
			}
		}
	case uv.MouseWheelEvent:
		switch e.Mouse().Button {
		case uv.MouseWheelUp:
			p.move(c, -listWheel)
		case uv.MouseWheelDown:
			p.move(c, listWheel)
		}
	case uv.MouseEvent, uv.PasteEvent, input.PasteEnd:
	}
	return true
}

// choose answers with the chosen row, or the ticked rows.
func (p *Pick) choose(c *Client) {
	lp := p.lp
	if c.luaPrompt != lp {
		return
	}
	switch {
	case lp.req.Prompt.Multiple:
		ids := []string{}
		for i, it := range lp.req.Prompt.Items {
			if p.ticked[i] {
				ids = append(ids, it.ID)
			}
		}
		p.answer(c, map[string]any{"ids": ids})
	case p.other && p.sel == len(p.items):
		c.openLuaInput(lp, "", "")
	case p.sel < len(p.items):
		p.answer(c, map[string]any{"ids": []string{lp.req.Prompt.Items[p.sel].ID}})
	}
}

func (p *Pick) answer(c *Client, result any) {
	p.closing = true
	c.answerLuaPrompt(p.lp, result)
	c.clearOverlay(p)
}

// Close implements Overlay: a pick closed before it is answered is
// cancelled.
func (p *Pick) Close(c *Client) {
	if p.closing {
		return
	}
	p.closing = true
	if lp := p.lp; c.luaPrompt == lp && lp.ov == Overlay(p) {
		c.answerLuaPrompt(lp, map[string]any{"cancelled": true})
	}
}

// Draw implements Overlay: the heading with the keys at its right, then
// the item rows from top: a box with multiple, the title, the subtitle
// faint after it, the detail at the right edge. The cursor is hidden.
func (p *Pick) Draw(c *Client, f *render.Frame) error {
	f.Cursor.Visible = false
	y0, w := c.listY0(), f.W
	rows := min(c.listRows(), f.H-y0)
	if rows <= 0 || w <= 0 {
		return nil
	}
	f.Fill(0, y0, w, rows, render.Cell{Text: " ", Width: 1})
	hint := " Enter choose, Escape cancel"
	if p.lp.req.Prompt.Multiple {
		hint = " Space tick, Enter done, Escape cancel"
	}
	end := w
	if lineedit.Width(p.label)+len(hint) <= w { // the label first
		end = w - len(hint)
		f.Text(end, y0, hint, styleHelpDim)
	}
	drawCut(f, 0, y0, end, p.label, styleHeading)
	p.follow(c)
	for r := range rows - 1 {
		i, y := p.top+r, y0+1+r
		if i >= p.count() {
			break
		}
		st := render.Style{}
		if i == p.sel {
			st.Attrs = render.AttrInverse
			f.Fill(0, y, w, 1, render.Cell{Text: " ", Width: 1, Style: st})
		}
		if i == len(p.items) {
			drawCut(f, 0, y, w, "other…", st)
			continue
		}
		it := p.items[i]
		x := 0
		if p.lp.req.Prompt.Multiple {
			box := "[ ] "
			if p.ticked[i] {
				box = "[x] "
			}
			x, _ = drawChars1(f, 0, y, w, box, st)
		}
		end := w
		if it.Detail != "" {
			dw := min(lineedit.Width(it.Detail), w/3)
			end = max(w-dw-1, x)
			drawCut(f, end+1, y, w, it.Detail, st)
		}
		tx, cut := drawChars1(f, x, y, end, it.Title, st)
		if cut {
			drawCut(f, x, y, end, it.Title, st) // again, ending with …
			continue
		}
		if x = tx; it.Subtitle != "" && x+1 < end {
			dim := st
			dim.Attrs |= render.AttrFaint
			drawCut(f, x+1, y, end, it.Subtitle, dim)
		}
	}
	return nil
}
