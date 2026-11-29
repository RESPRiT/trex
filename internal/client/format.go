package client

import (
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	uv "github.com/charmbracelet/ultraviolet"
	"go.mitchellh.com/libghostty"

	"github.com/RESPRiT/trex/internal/command"
	"github.com/RESPRiT/trex/internal/keys"
	"github.com/RESPRiT/trex/internal/rex"
)

// condFormat expands s, a tmux format, for if-shell -F's condition about
// block, the pane it runs against ("" for none). Only what tmux's default
// mouse bindings use is understood: literal text, #{name} for the
// variables pane_in_mode, pane_floating_flag, alternate_on and
// mouse_any_flag, and the
// boolean operators #{||:a,b,...}, #{&&:a,b,...} and #{!:a}, nested up
// to maxCondDepth. Anything else (another variable, modifier or operator,
// #{?...}, #P, ##) is an error naming it, so a binding that depends on it
// is visibly unsupported. An unterminated #{...} expands to nothing, and
// ends the expansion: what came before it stands, as in tmux. It
// reads s once, left to right, so its cost is linear in s.
//
// General formats are out of scope (the project owner skipped them, with
// the status-line options of features.md #28): this is a condition
// evaluator, not to be used for the status line or prompt prefills.
func (c *Client) condFormat(s, block string) (string, error) {
	p := &condParser{c: c, block: block, s: s}
	return p.text(0, "")
}

// condTrue reports whether s is true, as tmux's if-shell -F judges it:
// its expansion is neither empty nor starts with 0.
func (c *Client) condTrue(s, block string) (bool, error) {
	v, err := c.condFormat(s, block)
	return v != "" && v[0] != '0', err
}

// expandFormats expands tmux's short formats in s for block's pane: #S
// the session's name, #W its window's name as the status line shows it
// (windowLabel, automatic names included), #I that window's number
// (from base-index), #P the pane's number in its window (paneOrder, from
// pane-base-index), and ## a single #. Any
// other # sequence, #{...} included, is left as it is. It makes one
// pass, so text it puts in is never read again. For a block not in the
// view, #W, #I and #P expand to "", and #P too for one its window's
// layout doesn't place (the view's blocks and its layout tree are
// separate lists, which trex doesn't check against each other).
func (c *Client) expandFormats(s, block string) string {
	if !strings.Contains(s, "#") {
		return s
	}
	var w *rex.Window
	if block != "" {
		w = c.windowOf(block)
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '#' || i+1 == len(s) {
			b.WriteByte(s[i])
			continue
		}
		switch s[i+1] {
		case 'S':
			b.WriteString(c.view.Label)
		case 'W':
			if w != nil {
				b.WriteString(c.windowLabel(w))
			}
		case 'I':
			if w != nil {
				b.WriteString(strconv.Itoa(c.windowNumbers().shown(windowIndex(c.view.Windows, w.WindowID))))
			}
		case 'P':
			if w != nil {
				if i := slices.Index(paneOrder(w), block); i >= 0 {
					b.WriteString(strconv.Itoa(c.paneNumbers().shown(i)))
				}
			}
		case '#':
			b.WriteByte('#')
		default:
			b.WriteByte('#')
			continue
		}
		i++
	}
	return b.String()
}

// maxCondDepth is how deep #{...} may nest in a condition.
const maxCondDepth = 32

// truth is an operator argument's truth, as tmux's format_true: neither
// empty nor "0".
func truth(s string) bool { return s != "" && s != "0" }

func boolString(v bool) string {
	if v {
		return "1"
	}
	return "0"
}

// condParser reads a condition from s[i:].
type condParser struct {
	c            *Client
	block        string
	s            string
	i            int
	unterminated bool // the input ended inside a #{...}
}

// text expands literal text and #{...} items from p.i, up to the end of
// the input or, inside an item (depth > 0), a byte of stops, which it
// leaves unread.
func (p *condParser) text(depth int, stops string) (string, error) {
	var b strings.Builder
	for p.i < len(p.s) {
		ch := p.s[p.i]
		if depth > 0 && strings.IndexByte(stops, ch) >= 0 {
			return b.String(), nil
		}
		if ch != '#' {
			b.WriteByte(ch)
			p.i++
			continue
		}
		if p.i+1 >= len(p.s) || p.s[p.i+1] != '{' {
			r, _ := utf8.DecodeRuneInString(p.s[p.i+1:])
			next := string(r)
			if p.i+1 >= len(p.s) {
				next = ""
			}
			return "", unsupportedf("unsupported format: #%s", next)
		}
		p.i += 2
		v, err := p.item(depth + 1)
		if err != nil {
			return "", err
		}
		if p.unterminated {
			// The input ended inside the item: what came before it
			// stands, as in tmux.
			return b.String(), nil
		}
		b.WriteString(v)
	}
	if depth > 0 {
		p.unterminated = true
	}
	return b.String(), nil
}

// item expands one #{...} whose inside starts at p.i, reading past its }.
func (p *condParser) item(depth int) (string, error) {
	if depth > maxCondDepth {
		return "", fmt.Errorf("format nested too deep (more than %d)", maxCondDepth)
	}
	rest := p.s[p.i:]
	switch {
	case strings.HasPrefix(rest, "||:"), strings.HasPrefix(rest, "&&:"):
		and := rest[0] == '&'
		p.i += 3
		result := and
		for {
			v, err := p.text(depth, ",}")
			if err != nil || p.i >= len(p.s) {
				return "", err
			}
			if and {
				result = result && truth(v)
			} else {
				result = result || truth(v)
			}
			if p.s[p.i] == '}' {
				p.i++
				return boolString(result), nil
			}
			p.i++ // the comma
		}
	case strings.HasPrefix(rest, "==:"), strings.HasPrefix(rest, "!=:"):
		// String comparison, as tmux's #{==:a,b} and #{!=:a,b}.
		eq := rest[0] == '='
		p.i += 3
		a, err := p.text(depth, ",}")
		if err != nil || p.i >= len(p.s) {
			return "", err // or unterminated: as #{...}
		}
		if p.s[p.i] != ',' {
			return "", fmt.Errorf("#{%s...} takes two arguments", rest[:3])
		}
		p.i++
		b, err := p.text(depth, "}")
		if err != nil || p.i >= len(p.s) {
			return "", err
		}
		p.i++
		return boolString((a == b) == eq), nil
	case strings.HasPrefix(rest, "!:"):
		p.i += 2
		v, err := p.text(depth, "}")
		if err != nil || p.i >= len(p.s) {
			return "", err
		}
		p.i++
		return boolString(!truth(v)), nil
	}
	j := closingBrace(rest)
	if j < 0 {
		p.unterminated, p.i = true, len(p.s)
		return "", nil
	}
	name := rest[:j] // the whole item, a nested one included
	switch name {
	case "pane_in_mode", "pane_floating_flag", "alternate_on", "mouse_any_flag", "host", "host_short":
	default:
		if len(name) > maxShownFormat {
			cut := maxShownFormat
			for cut > 0 && !utf8.RuneStart(name[cut]) {
				cut--
			}
			name = name[:cut] + "..."
		}
		return "", unsupportedf("unsupported format: #{%s}", strings.ToValidUTF8(name, "\uFFFD"))
	}
	p.i += j + 1
	return p.c.condVar(name, p.block), nil
}

// maxShownFormat is the most bytes of an unsupported format an error
// shows: more than a status line holds.
const maxShownFormat = 200

// closingBrace returns the index in s of the } that closes the #{ just
// before s, counting the #{...} nested in it, or -1 if none does.
func closingBrace(s string) int {
	depth := 0
	for i := 0; i < len(s); i++ {
		switch {
		case s[i] == '#' && i+1 < len(s) && s[i+1] == '{':
			depth++
			i++
		case s[i] == '}':
			if depth == 0 {
				return i
			}
			depth--
		}
	}
	return -1
}

// checkCondFormat judges a condition's shape without any client state:
// an error for what condFormat refuses, and, stricter than tmux (which
// expands it to nothing), for an unterminated #{.
func checkCondFormat(s string) error {
	p := &condParser{s: s}
	if _, err := p.text(0, ""); err != nil {
		return err
	}
	if p.unterminated {
		return unsupportedf("unterminated format: %s", s)
	}
	return nil
}

// condVar is a variable's value for block, from its mode and its mirror:
// "" without a pane (or a mirror), as tmux gives nothing without one.
func (c *Client) condVar(name, block string) string {
	switch name {
	case "host", "host_short":
		h, _ := os.Hostname()
		if name == "host_short" {
			h, _, _ = strings.Cut(h, ".")
		}
		return h
	}
	if block == "" {
		return ""
	}
	switch name {
	case "pane_in_mode":
		return boolString(c.paneModes[block] != nil)
	case "pane_floating_flag":
		return boolString(c.isFloating(block))
	case "alternate_on", "mouse_any_flag":
		p := c.pane(block)
		if p == nil {
			return ""
		}
		if name == "alternate_on" {
			s, err := p.Term.ActiveScreen()
			if err != nil {
				return ""
			}
			return boolString(s == libghostty.ScreenAlternate)
		}
		// Whether the terminal reports mouse events at all: asked of the
		// oracle (wouldReport) as a left press, which every mode reports,
		// so the answer is the terminal's real state, the mode set last,
		// and the flag is on wherever the wheel or a press would reach the
		// program. libghostty's MouseTracking reads the mode bits instead,
		// which stay set for a mode set after reporting was turned off
		// (?1000h ?1002h ?1002l).
		return boolString(c.wouldReport(block, &mouseEvent{Kind: keys.MouseDown, Button: uv.MouseLeft}))
	}
	return ""
}

// unsupported is an error for usage tmux takes and trex refuses, which a
// config skips rather than counts as an error (command.ErrUnsupported).
type unsupported struct{ msg string }

func (e *unsupported) Error() string        { return e.msg }
func (e *unsupported) Is(target error) bool { return target == command.ErrUnsupported }

func unsupportedf(format string, args ...any) error {
	return &unsupported{fmt.Sprintf(format, args...)}
}
