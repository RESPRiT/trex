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
	"github.com/RESPRiT/trex/internal/hosts"
	"github.com/RESPRiT/trex/internal/keys"
	"github.com/RESPRiT/trex/internal/rex"
)

// condFormat expands s, a tmux format, for if-shell -F's condition about
// block, the pane it runs against ("" for none). It understands what
// tmux's default mouse bindings use and what a style option's colours
// commonly choose with (expandStyle):
//
//   - literal text, with ## for #, #, for a comma and #} for a brace; a #
//     before any other character but tmux's short aliases (#D #F #H #h #I
//     #P #S #T #W), #( and #[ is itself, as in tmux (measured);
//   - #{name} for the variables pane_in_mode, pane_floating_flag,
//     alternate_on, mouse_any_flag, host, host_short, server_host (trex's
//     own: SetServerHost) and client_tty (the outer terminal's path,
//     Options.tty), and #{@name} for a user option ("" while unset);
//   - #{||:a,b,...}, #{&&:a,b,...}, #{!:a}, #{!!:a}, #{==:a,b} and
//     #{!=:a,b}, whose last argument runs to the }, its commas included;
//   - #{m:pattern,string} (fnmatch), with the flags i (case-insensitive)
//     and r (pattern is a regular expression);
//   - #{?cond,a,b} and its chain #{?c1,a,c2,b,...,else}, a condition
//     being a variable's name or a format, as tmux has it (#{?1,...} is
//     the variable 1).
//
// Items nest up to maxCondDepth. Every part must be understood, a branch
// not taken too. Anything else (another variable, modifier or operator,
// #P, #(...)) is an error naming it, so what depends on it is visibly
// unsupported. An unterminated #{...} expands to nothing, and ends the
// expansion: what came before it stands, as in tmux. It reads s once,
// left to right, so its cost is linear in s, but for #{m:...}: a match
// costs up to its pattern's length times its string's, and the matches
// of one expansion share a budget of maxMatchWork (beyond it the format
// is refused as unsupported).
//
// General formats are out of scope (the project owner skipped them, with
// the status-line options of features.md #28): this is a condition
// evaluator, not to be used for the status line's text or prompt
// prefills.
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
	shape        bool // judging the shape only: a user option and client_tty are ""
	work         int  // the steps #{m:...} took so far (maxMatchWork)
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
			if p.i+1 < len(p.s) && strings.IndexByte("#,}", p.s[p.i+1]) >= 0 {
				b.WriteByte(p.s[p.i+1]) // an escape
				p.i += 2
				continue
			}
			if p.i+1 < len(p.s) && strings.IndexByte(hashSpecial, p.s[p.i+1]) < 0 {
				b.WriteByte('#') // itself, as in tmux
				p.i++
				continue
			}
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

// hashSpecial are the characters after a # that make it more than
// itself: tmux's short aliases, #( (a shell command) and #[ (a style).
const hashSpecial = "DFHhIPSTW(["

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
		a, b, ok, err := p.pair(depth, rest[:3])
		if !ok {
			return "", err // or unterminated: as #{...}
		}
		return boolString((a == b) == eq), nil
	case strings.HasPrefix(rest, "m:"), strings.HasPrefix(rest, "m/"):
		op, fold, re, err := matchOp(rest)
		if err != nil {
			return "", err
		}
		p.i += len(op)
		pat, str, ok, err := p.pair(depth, op)
		if !ok {
			return "", err
		}
		// The expansion's matches share maxMatchWork, charged before each
		// runs, and one past it is refused: fnmatch costs up to
		// len(pat)*len(str) steps; a regular expression is charged by its
		// compiled program (regexMatch).
		var m bool
		if re {
			m, err = regexMatch(pat, str, fold, &p.work)
		} else {
			if len(pat) > maxMatchWork || len(str) > maxMatchWork {
				p.work = maxMatchWork + 1 // and no product to overflow
			} else {
				p.work += max(len(pat), 1) * max(len(str), 1)
			}
			if p.work > maxMatchWork {
				err = errMatchWork
			} else {
				m, err = fnmatch(pat, str, fold)
			}
		}
		if err != nil {
			return "", unsupportedf("#{%s...}: %v", op, err)
		}
		return boolString(m), nil
	case strings.HasPrefix(rest, "!:"), strings.HasPrefix(rest, "!!:"):
		not := rest[1] == ':'
		p.i += 3
		if not {
			p.i--
		}
		v, err := p.text(depth, "}")
		if err != nil || p.i >= len(p.s) {
			return "", err
		}
		p.i++
		return boolString(truth(v) != not), nil
	case strings.HasPrefix(rest, "?"):
		p.i++
		return p.choose(depth)
	}
	j := closingBrace(rest)
	if j < 0 {
		p.unterminated, p.i = true, len(p.s)
		return "", nil
	}
	name := rest[:j] // the whole item, a nested one included
	v, err := p.lookup(name)
	if err != nil {
		return "", err
	}
	p.i += j + 1
	return v, nil
}

// pair reads the two arguments of op (as written, for errors) from p.i,
// through its }: a up to the first comma, b the rest, commas included,
// as tmux reads #{==:a,b,c} (measured: a against "b,c"). ok is false for
// an error, or for input that ends first (p.unterminated).
func (p *condParser) pair(depth int, op string) (a, b string, ok bool, err error) {
	a, err = p.text(depth, ",}")
	if err != nil || p.i >= len(p.s) {
		return "", "", false, err
	}
	if p.s[p.i] != ',' {
		return "", "", false, unsupportedf("#{%s...} takes two arguments", op)
	}
	p.i++
	b, err = p.text(depth, "}")
	if err != nil || p.i >= len(p.s) {
		return "", "", false, err
	}
	p.i++
	return a, b, true, nil
}

// matchOp reads the operator at the start of rest, m: or m/flags:,
// returning it with its flags: i folds case, r takes the pattern as a
// regular expression. Another flag is an error.
func matchOp(rest string) (op string, fold, re bool, err error) {
	k := strings.IndexByte(rest, ':')
	if k < 0 || strings.ContainsAny(rest[:k], "{}#,") {
		return "", false, false, unsupportedf("unsupported format: #{%s}", shorten(rest))
	}
	op = rest[:k+1]
	if len(op) > 2 {
		for _, f := range op[2:k] {
			switch f {
			case 'i':
				fold = true
			case 'r':
				re = true
			default:
				return "", false, false, unsupportedf("unsupported format: #{%s...}", op)
			}
		}
	}
	return op, fold, re, nil
}

// choose expands #{?...}, its inside from p.i (past the ?), through its
// }: a condition and a value, then more of both, then perhaps the value
// for none true, as tmux has it (measured). A condition written without
// a # is a variable's name, else a format whose expansion is judged
// (truth). Every part is expanded, and every condition judged, chosen or
// not.
func (p *condParser) choose(depth int) (string, error) {
	type part struct {
		v    string
		bare bool // written without a #
	}
	var parts []part
	for {
		start := p.i
		v, err := p.text(depth, ",}")
		if err != nil || p.i >= len(p.s) {
			return "", err // or unterminated: as #{...}
		}
		parts = append(parts, part{v, !strings.Contains(p.s[start:p.i], "#")})
		if p.s[p.i] == '}' {
			p.i++
			break
		}
		p.i++ // the comma
	}
	if len(parts) < 2 {
		return "", unsupportedf("#{?...} takes a condition and a value")
	}
	chosen := -1
	for k := 0; k+1 < len(parts); k += 2 {
		cond := parts[k].v
		if parts[k].bare && cond != "" {
			v, err := p.lookup(cond)
			if err != nil {
				return "", err
			}
			cond = v
		}
		if truth(cond) && chosen < 0 {
			chosen = k + 1
		}
	}
	switch {
	case chosen >= 0:
		return parts[chosen].v, nil
	case len(parts)%2 == 1:
		return parts[len(parts)-1].v, nil
	}
	return "", nil
}

// errMatchWork is the error for a match past maxMatchWork.
var errMatchWork = fmt.Errorf("pattern and string too long to match (more than %d steps)", maxMatchWork)

// maxMatchWork is the most steps (pattern length times string length,
// in bytes) the #{m:...} matches of one expansion may take. Measured on
// an M-series Mac, the worst shapes at this budget (* then a long
// literal or long brackets that mismatch at the end, and /r) take 5 to
// 18 ms; ten times it took 20 to 90 ms, too long for a status line
// expanded for each frame.
const maxMatchWork = 1_000_000

// lookup is variable name's value: an error for one trex doesn't know.
// Without a client (a config's %if) a user option and client_tty are
// unknown too, unless only the shape is checked (shape).
func (p *condParser) lookup(name string) (string, error) {
	switch {
	case name == "pane_in_mode", name == "pane_floating_flag", name == "alternate_on",
		name == "mouse_any_flag", name == "host", name == "host_short":
		// TODO: host and host_short call os.Hostname each time, so for
		// each frame from a status-style; #H and #h, their short
		// aliases, are refused though these work.
		return p.c.condVar(name, p.block), nil
	case name == "server_host":
		return serverHost, nil
	case p.shape && (name == "client_tty" || userOption(name)):
		return "", nil
	case p.c != nil && name == "client_tty":
		return p.c.opts.tty, nil
	case p.c != nil && userOption(name):
		return p.c.opt.String(name), nil
	}
	return "", unsupportedf("unsupported format: #{%s}", shorten(name))
}

// serverHost is #{server_host}. A package variable, as a config's %if is
// judged before there is a client.
var serverHost string

// SetServerHost sets #{server_host}: the label, or host in an address, of
// the server trex attaches to, "" for a local socket. The status line shows
// it after the session's name. Call it before LoadConfig, whose %if reads it.
func SetServerHost(host string) { serverHost = host }

// statusSession is the session's name in the status line: its label, then
// @ and the server's host if it isn't this machine's, as trex attach takes
// it for a host in the list.
//
// TODO: switching servers in place needs the host on the Client, not here.
func statusSession(label string) string {
	if serverHost == "" {
		return label
	}
	return hosts.JoinTarget(label, serverHost)
}

// userOption reports whether name, inside #{...}, names a user option.
func userOption(name string) bool {
	return strings.HasPrefix(name, "@") && len(name) > 1 && !strings.ContainsAny(name, "#{}")
}

// shorten is s cut to maxShownFormat bytes, whole characters, with ...
// if cut, and made valid UTF-8, for an error to show.
func shorten(s string) string {
	if len(s) > maxShownFormat {
		cut := maxShownFormat
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		s = s[:cut] + "..."
	}
	return strings.ToValidUTF8(s, "\uFFFD")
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
	p := &condParser{s: s, shape: true}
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
