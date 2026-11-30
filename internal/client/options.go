package client

import (
	"bytes"
	"fmt"
	"time"

	uv "github.com/charmbracelet/ultraviolet"

	"github.com/RESPRiT/trex/internal/command"
	"github.com/RESPRiT/trex/internal/keys"
	"github.com/RESPRiT/trex/internal/options"
	"github.com/RESPRiT/trex/internal/render"
)

// Options (#26): trex keeps tmux's options (internal/options), set with
// set-option. The ones trex supports take effect here (optionChanged);
// the rest of tmux's are kept with no effect.
//
//   - prefix, prefix2: the keys that switch to the prefix table (None
//     for no key), matched by either of a key's names (keys.Name or
//     keys.OwnName). They are shown, in the status line, help and
//     messages, by keys.Name's spelling (C-a), however they were set.
//     The pending prefix shows the one pressed.
//
//     The send-prefix rule. The default tables bind C-b to send-prefix,
//     as tmux's do, and set -g prefix changes no binding, as in tmux 3.8
//     (measured: with tmux's defaults, set -g prefix C-a leaves C-b bound
//     to send-prefix and C-a unbound; the user binds C-a send-prefix).
//     -prefix X stands in for tmux's default, so that the prefix pressed
//     twice sends it: it is applied over the defaults as set -g prefix X,
//     the default C-b send-prefix binding is dropped (unless X is C-b),
//     and X is bound to send-prefix unless a binding other than a default
//     has X (a default one, such as d's detach for -prefix d, is set
//     aside). That send-prefix binding is trex's: while it is still in
//     place (nobody rebound or unbound X), a later set -g prefix Y moves
//     it to Y by the same rule, putting back the default it set aside on
//     X; prefix None just removes it. Once the user rebinds or unbinds X,
//     it is the user's, and nothing follows the prefix any more.
//   - repeat-time, initial-repeat-time: bind-key -r (repeat.go).
//   - display-time: how long a message shows (flash); trex's default is
//     3000, tmux's 750. 0 shows it until a key is pressed.
//   - word-separators: copy mode's word motions.
//   - automatic-rename: off stops naming windows after their programs.
//   - set-clipboard: on forwards programs' copies (#30) and copies copy
//     mode's to the outer terminal; external only copy mode's; off
//     neither. trex's default is on, tmux's external.
//   - mode-keys: vi only (emacs is refused and logged); renumber-windows:
//     on only (off is refused and logged); set-titles: #31's title.
//   - mouse: the mouse at attach (-mouse wins over the config), then
//     turned on or off at once (setMouse); -u goes back to the startup
//     value.
//   - base-index, pane-base-index: the numbers windows and panes show and
//     are named by (index.go); a change renumbers at once.
//   - bell-action: which bells ring the outer terminal (bellRings): any,
//     none, current (the active window's) or other (the other windows').
//     The status line's bell mark doesn't depend on it.
//   - window-size: latest or manual, read at each claim (claimMode);
//     largest and smallest are refused.
//   - status, status-position, status-style, status-bg, status-fg: the
//     status line's row and colours (statusopts.go).
//   - pane-border-style, pane-active-border-style: the borders' styles
//     (draw.go, frameBorders).
//   - pane-border-indicators: colour and both split the line between
//     two panes (layout's ActiveBorder); arrows aren't drawn.
//   - pane-border-status: floating panes' status lines and controls
//     (floatctl.go); top and bottom draw no tiled pane's.
//   - display-panes-time, display-panes-colour,
//     display-panes-active-colour: display-panes (displaypanes.go); a
//     colour trex can't draw (a format, an X11 name) is the default's.
//
// The option values belong to the loop.

func init() { commands.UseTmuxNames() }

// optState is the client's options and what is made from them.
type optState struct {
	opt *options.Values
	// prefix2 is parsed from the prefix2 option (Key zero for None), and
	// prefix2Name its name ("" for None). Client.prefix and prefixName
	// are prefix's.
	prefix2     uv.Key
	prefix2Name string
	// pendingPrefix is the name of the prefix key that made the prefix
	// table pending, for the status line.
	pendingPrefix string
	// defaultBinds are the default bindings (defaultTables), which
	// -prefix may replace.
	defaultBinds map[*command.Binding]bool
	// sendBind is the send-prefix binding -prefix added (see the rule
	// above), nil once it is gone or the user's; sendBindKey is its key and
	// setAside the default binding it replaced there, if any.
	sendBind    *command.Binding
	sendBindKey string
	setAside    *command.Binding
	// rep is bind-key -r's repeat (repeat.go).
	rep repeatState
	// confMsgs is the config files' errors and skips (config.go), and
	// confFlash a load's summary waiting to be shown (flashConfig).
	confMsgs  []confMsg
	confFlash string
}

// initOptions sets up the options for a new client: tmux's defaults with
// trex's, then what the client's Options say (-prefix, -mouse).
func (c *Client) initOptions() error {
	c.opt = options.New()
	c.defaultBinds = map[*command.Binding]bool{}
	for _, n := range c.tables.Names() {
		for _, b := range c.tables.Find(n).List() {
			c.defaultBinds[b] = true
		}
	}
	c.loadPrefixes()
	c.runStartupConfig(c.opts.Config)
	return c.applyFlags()
}

// applyFlags applies the command line's flags over the options, as
// startup values (options.Values.SetStartup: not the user's for -o, and
// what -u goes back to): -prefix, and -mouse, which is the mouse at
// attach.
func (c *Client) applyFlags() error {
	// The mouse at attach: -mouse if given, else the config's, else the
	// default (Options.Mouse, true from the command line).
	if !c.opts.MouseGiven && c.opt.IsSet("mouse") {
		c.opts.Mouse = c.opt.Flag("mouse")
	} else {
		c.opt.SetStartup("mouse", onOff(c.opts.Mouse))
	}
	if c.opts.TitleGiven {
		c.opt.SetStartup("set-titles", onOff(c.opts.Titles))
	}
	if c.opts.Prefix != "" {
		if err := c.applyPrefixFlag(c.opts.Prefix); err != nil {
			return err
		}
		c.warnPrefix("prefix", c.prefix, c.prefixName)
	}
	return nil
}

// warnPrefix says, once, on the status line and in the log, that the
// prefix key (option opt) is one a terminal without the kitty keyboard
// protocol can't send as such: ctrl+shift+letter, C-i (Tab), C-m
// (Enter), C-[ (Escape). The prefix it sets may then be unreachable.
func (c *Client) warnPrefix(opt string, k uv.Key, name string) {
	if name == "" || !legacyUnsendable(k) {
		return
	}
	c.flash(opt + " " + name + ": only terminals with the kitty keyboard protocol send this key")
}

// legacyUnsendable reports whether a legacy terminal can't send k as k:
// ctrl with shift and a letter (it sends ctrl and the letter), or ctrl
// with i, m or [ (it sends Tab, Enter or Escape), with or without alt.
func legacyUnsendable(k uv.Key) bool {
	if k.Mod&uv.ModCtrl == 0 || k.Mod&^(uv.ModCtrl|uv.ModShift|uv.ModAlt|uv.ModMeta) != 0 {
		return false
	}
	letter := k.Code >= 'a' && k.Code <= 'z'
	if k.Mod&uv.ModShift != 0 {
		return letter
	}
	return k.Code == 'i' || k.Code == 'm' || k.Code == '['
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

// applyPrefixFlag makes spelling (-prefix: any spelling keys.Parse
// takes, a code point in hex, or None) the prefix, by the send-prefix
// rule above.
func (c *Client) applyPrefixFlag(spelling string) error {
	name, ok := options.KeyName(spelling)
	if !ok {
		return fmt.Errorf("prefix: unknown key: %s", spelling)
	}
	old := c.prefixName
	if err := c.opt.SetStartup("prefix", name); err != nil {
		return fmt.Errorf("prefix: %w", err)
	}
	c.loadPrefixes()
	if k, err := keys.Parse(spelling); err == nil {
		c.prefix = k // as spelled: send-prefix sends this key
	}
	pt := c.tables.Table("prefix")
	if b := pt.Lookup(old); old != c.prefixName && b != nil && c.defaultBinds[b] && isSendPrefix(b) {
		pt.Unbind(old)
	}
	return c.bindSendPrefix()
}

// bindSendPrefix binds the prefix key to send-prefix as trex's binding
// (sendBind), unless the prefix is None or a binding other than a
// default has the key.
func (c *Client) bindSendPrefix() error {
	name := c.prefixName
	if name == "" {
		return nil
	}
	pt := c.tables.Table("prefix")
	old := pt.Lookup(name)
	if old != nil && !c.defaultBinds[old] {
		return nil
	}
	if err := bindKey(c.tables, "prefix", name, "send-prefix", "Send the prefix key"); err != nil {
		return err
	}
	c.sendBind, c.sendBindKey, c.setAside = pt.Lookup(name), name, old
	return nil
}

// moveSendPrefix moves trex's send-prefix binding to the new prefix key,
// if it is still in place, by the rule above.
func (c *Client) moveSendPrefix() {
	b := c.sendBind
	if b == nil || b.Key == c.prefixName {
		return
	}
	c.sendBind = nil
	pt := c.tables.Table("prefix")
	if pt.Lookup(c.sendBindKey) != b {
		return // the user's now
	}
	pt.Unbind(c.sendBindKey)
	if d := c.setAside; d != nil {
		pt.Bind(*d)
		c.defaultBinds[pt.Lookup(d.Key)] = true
	}
	c.bindSendPrefix() // can't fail: send-prefix parses
}

func isSendPrefix(b *command.Binding) bool {
	return len(b.Cmds) == 1 && b.Cmds[0].Spec.Name == "send-prefix" && len(b.Cmds[0].Argv) == 1
}

// prefixKey parses a prefix option's value: no key for None.
func prefixKey(v string) (uv.Key, string) {
	if v == "None" || v == "" {
		return uv.Key{}, ""
	}
	k, err := keys.Parse(v)
	if err != nil {
		return uv.Key{}, "" // the option checked it: can't happen
	}
	return k, keys.Name(k)
}

// loadPrefixes takes the prefix keys from the options.
func (c *Client) loadPrefixes() {
	c.prefix, c.prefixName = prefixKey(c.opt.String("prefix"))
	c.prefix2, c.prefix2Name = prefixKey(c.opt.String("prefix2"))
}

// enterPrefix makes the prefix table pending after the prefix key k.
func (c *Client) enterPrefix(k uv.Key) {
	c.endRepeat()
	c.table, c.pendingPrefix, c.dirty = "prefix", c.prefixOf(k), true
}

// keyIs reports whether k is the key named name ("" for none) by either
// of its names (keys.Name or keys.OwnName), as the prefix is matched.
func keyIs(k uv.Key, name string) bool {
	return name != "" && (keys.Name(k) == name || keys.OwnName(k) == name)
}

// keyIs is the package's keyIs, for commands.
func (c *Client) keyIs(k uv.Key, name string) bool { return keyIs(k, name) }

// prefixOf returns the name of the prefix key k is, prefix or prefix2,
// by either of k's names, or "" if it is neither.
func (c *Client) prefixOf(k uv.Key) string {
	switch {
	case keyIs(k, c.prefixName):
		return c.prefixName
	case keyIs(k, c.prefix2Name):
		return c.prefix2Name
	}
	return ""
}

// prefixShown is the pending prefix as the status line shows it: the
// key pressed, else the prefix, else prefix2.
func (c *Client) prefixShown() string {
	if c.pendingPrefix != "" {
		return c.pendingPrefix
	}
	return c.prefixHelpName()
}

// prefixHelpName is how help and messages name the prefix in front of a
// prefix table key: the prefix key's name, or prefix2's if prefix is
// None ("" if both are).
func (c *Client) prefixHelpName() string {
	if c.prefixName != "" {
		return c.prefixName
	}
	return c.prefix2Name
}

// displayTime is how long a message shows (display-time); 0 means until
// a key is pressed.
func (c *Client) displayTime() time.Duration {
	return time.Duration(c.opt.Number("display-time")) * time.Millisecond
}

// clipboardMode is set-clipboard's value: on, external or off.
func (c *Client) clipboardMode() string { return c.opt.String("set-clipboard") }

// titles reports whether trex sets the outer terminal's title, as
// set-titles says (on by default; -title=false makes its startup value
// off, which the prompt or a key may still change). Options with neither
// Titles nor TitleGiven (tests) never set it.
func (c *Client) titles() bool {
	return (c.opts.Titles || c.opts.TitleGiven) && c.opt.Flag("set-titles")
}

// flagGiven says why a config file can't set option name: the command
// line gave it (-prefix, -mouse, -title), or "" if it didn't.
func (c *Client) flagGiven(name string) string {
	switch {
	case name == "prefix" && c.opts.Prefix != "":
		return "-prefix was given"
	case name == "mouse" && c.opts.MouseGiven:
		return fmt.Sprintf("-mouse=%v was given", c.opts.Mouse)
	case name == "set-titles" && c.opts.TitleGiven:
		return fmt.Sprintf("-title=%v was given", c.opts.Titles)
	}
	return ""
}

// autoRename reports whether unnamed windows are named after their
// programs (automatic-rename).
func (c *Client) autoRename() bool { return c.opt.Flag("automatic-rename") }

// wordSeparators is copy mode's word separators (word-separators).
func (c *Client) wordSeparators() string { return c.opt.String("word-separators") }

// optionChanged applies a supported option's new value, set by a command
// run from x.
func (c *Client) optionChanged(x *Ctx, name string) {
	c.dirty = true
	switch name {
	case "prefix":
		c.loadPrefixes()
		c.moveSendPrefix()
		c.relogKeymap()
		c.warnPrefix("prefix", c.prefix, c.prefixName)
	case "prefix2":
		c.loadPrefixes()
		c.relogKeymap()
		c.warnPrefix("prefix2", c.prefix2, c.prefix2Name)
	case "word-separators":
		for _, m := range c.paneModes {
			if cm, ok := m.(*copyMode); ok {
				cm.v.Separators = c.wordSeparators()
			}
		}
	case "mouse":
		// At startup the config's value is the mouse at attach (applyFlags);
		// once attached it applies at once.
		if c.r != nil {
			c.setMouse(c.opt.Flag("mouse"))
		}
	case "status", "status-position", "status-style", "status-bg", "status-fg":
		skip, fromFile := c.optionSkip(x)
		c.statusOptionChanged(name, skip, fromFile)
	case "pane-border-style":
		skip, fromFile := c.optionSkip(x)
		c.setStyleOpt(&c.borderOpt, skip, fromFile)
	case "pane-active-border-style":
		skip, fromFile := c.optionSkip(x)
		c.setStyleOpt(&c.activeOpt, skip, fromFile)
	case "pane-border-status":
		// TODO: tiled panes' status lines (floatctl.go).
		if v := c.opt.String(name); v == "top" || v == "bottom" {
			skip, _ := c.optionSkip(x)
			skip("pane-border-status " + v + ": trex draws status lines on floating panes only")
		}
	}
}

// optionSkip is how an option set by a command run from x reports what
// trex doesn't take of it: a skip line from a config file (fromFile),
// else a message, as a refused value's.
func (c *Client) optionSkip(x *Ctx) (skip func(string), fromFile bool) {
	if x != nil && x.Src == SrcFile {
		return x.reportSkip, true
	}
	return func(msg string) { logSkip(msg); c.flash(msg) }, false
}

// bindingsChanged is called when bindings in table changed: Rex's
// bindings that trex shadows are logged again if the root table did.
func (c *Client) bindingsChanged(table string) {
	if table == "root" || table == "prefix" {
		c.relogKeymap()
	}
	c.dirty = true
}

// relogKeymap logs again which of Rex's bindings trex shadows, once the
// prefix or the root table changed, if the keymap has been fetched.
func (c *Client) relogKeymap() {
	if c.keymap.fetched {
		c.logKeymap()
	}
}

// mouseDrainTime is how long after the mouse turns off the parser still
// takes ESC [ as perhaps a mouse report's start (input.Parser.Mouse), for
// reports the terminal sent before it took the change.
const mouseDrainTime = time.Second

// setMouse turns the outer terminal's mouse reporting on or off at once
// (set -g mouse): the sequence Enter and Leave use goes out between
// frames, before anything else queued (outMouse). Turning it off ends a
// gesture in progress as focus out does (abandonGesture: the owner gets
// its releases, a copy-mode drag ends and its auto-scroll stops), and
// reports still arriving are dropped (handleInput); the parser keeps
// waiting for split reports until mouseDrainTime after the off went out
// (mouseFlushed).
func (c *Client) setMouse(on bool) {
	if on == c.mouseReporting {
		return
	}
	c.mouseReporting = on
	c.oob.put(outMouse, render.MouseReporting(on), time.Time{})
	// Either sequence leaves 1003 off: syncMotion turns it on again
	// after an on, at the same frame, if a program wants it.
	c.oob.drop(outMotion)
	c.mouseMotion = false
	c.motionChanged()
	c.dirty = true
	c.mouseDrain.Stop()
	c.mouseDrain = nil
	c.input.p.Mouse = true // until mouseDrainTime after an off is sent
	if !on {
		c.endStaleGesture(uv.BlurEvent{})
		c.mouse.hover.waiting = nil
	}
}

// mouseFlushed is told how flushOOB's Send of seq, a MouseReporting
// sequence, went. A failed Send is queued again after titleRetry, as a
// title is. The screen is told (SetMouse) of an off once it went out, and
// of an on as soon as it was tried: part of it may have reached the
// terminal, which Leave must then turn off. The parser's drain starts
// when an off has gone out, so reports the terminal sent until it took
// the change are still read whole.
func (c *Client) mouseFlushed(seq []byte, err error, now time.Time) {
	on := bytes.Equal(seq, render.MouseReporting(true))
	if err != nil {
		c.oob.put(outMouse, seq, now.Add(titleRetry))
	}
	if m, ok := c.r.(interface{ SetMouse(bool) }); ok && (err == nil || on) {
		m.SetMouse(on)
	}
	if err != nil || on {
		return
	}
	c.mouseDrain.Stop()
	c.mouseDrain = c.after(mouseDrainTime, func() {
		c.mouseDrain = nil
		if !c.mouseReporting {
			c.input.p.Mouse = false
			c.armInput()
		}
	})
}
