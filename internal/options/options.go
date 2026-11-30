// Package options holds trex's options, set with tmux's set-option: every
// option tmux 3.8 has (tmux_options.go, measured from tmux by
// scripts/gentmux.go), with its type, scope and default; what trex does
// with each (trex.go); the values set; and set-option's rules and error
// messages, as tmux words them.
//
// trex keeps one value per option, whatever its scope: it has one client
// and one session. The scope flags (-g, -s, -w, -p) are accepted and
// don't matter, as tmux too accepts an option with the "wrong" scope flag.
//
// A Values is not safe for concurrent use: the client's loop owns it. A
// nil *Values reads every option at its default.
package options

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/RESPRiT/trex/internal/keys"
)

// Type is an option's type, which says what values it takes.
type Type int

const (
	String Type = iota // any text
	Flag               // on or off (also yes/no, 1/0); no value toggles
	Number             // a decimal number between Min and Max
	Choice             // one of Choices; no value toggles the first two
	Key                // a key name, or None
	Colour             // a colour (IsColour, or a format for most); no effect
	Style              // a style: trex takes any value (no effect)
)

// Scope is the scope tmux gives an option.
type Scope int

const (
	Server Scope = iota
	Session
	Window // window and pane options
)

// Class is what trex does with an option.
type Class int

const (
	// Accepted options are kept, with no effect in trex: tmux knows
	// them, so a tmux configuration may set them.
	Accepted Class = iota
	// Supported options change what trex does.
	Supported
	// User options (@name) are any text, kept for the user.
	User
)

// Def describes an option.
type Def struct {
	Name     string
	Scope    Scope
	Type     Type
	Array    bool     // an array option: set replaces it, -a appends
	Default  string   // tmux's default, or trex's (trex.go)
	Defaults []string // an array option's default elements
	Min, Max int64    // a Number's bounds
	Choices  []string // a Choice's values; the first two are those no value toggles
	// A Colour's error for a value it doesn't take ("bad colour" or
	// "invalid colour", as tmux words it for this option), and whether
	// it takes "".
	ColourMsg string
	EmptyOK   bool

	Class Class
	// Refuse, if set, returns why trex can't do what v asks of a
	// supported option ("" if it can). A refused value leaves the option
	// as it was.
	Refuse func(v string) string
}

// defs are every option, sorted by name, with trex's changes applied.
var (
	defs   []*Def
	byName = map[string]*Def{}
)

func init() {
	for i := range tmuxOptions {
		d := tmuxOptions[i]
		if t, ok := trexOptions[d.Name]; ok {
			d.Class = Supported
			if t.dflt != "" {
				d.Default = t.dflt
			}
			d.Refuse = t.refuse
		}
		defs = append(defs, &d)
		byName[d.Name] = &d
	}
	slices.SortFunc(defs, func(a, b *Def) int { return strings.Compare(a.Name, b.Name) })
	for name := range trexOptions {
		if byName[name] == nil {
			panic("options: trex supports " + name + ", which tmux doesn't have")
		}
	}
}

// Defs returns every option but user options, sorted by name.
func Defs() []*Def { return slices.Clone(defs) }

// Lookup finds an option by its exact name or an unambiguous prefix of
// one, as tmux does; a user option (@name) by its exact name. It fails
// with tmux's messages: "invalid option: X" or "ambiguous option: X".
func Lookup(name string) (*Def, error) {
	if strings.HasPrefix(name, "@") {
		return &Def{Name: name, Type: String, Class: User}, nil
	}
	if d := byName[name]; d != nil {
		return d, nil
	}
	var found *Def
	if name != "" {
		for _, d := range defs {
			if strings.HasPrefix(d.Name, name) {
				if found != nil {
					return nil, fmt.Errorf("ambiguous option: %s", name)
				}
				found = d
			}
		}
	}
	if found == nil {
		return nil, fmt.Errorf("invalid option: %s", name)
	}
	return found, nil
}

// Values are the options' values.
type Values struct {
	vals   map[string]string // set scalar options and user options
	arrays map[string]*array // set array options
	byUser map[string]bool   // options set since Baseline
	start  map[string]string // startup values (SetStartup), over the defaults
}

// array is a set array option's elements, by index: sparse, so an
// index costs nothing in proportion to its size, and an element is set
// in O(1).
type array struct {
	elems map[uint64]string
	free  uint64 // no index below it is free: where -a's search starts
}

// New returns every option at its default.
func New() *Values {
	return &Values{vals: map[string]string{}, arrays: map[string]*array{}, byUser: map[string]bool{}, start: map[string]string{}}
}

// Baseline makes every value set so far count as not set by the user:
// the values trex sets itself at startup (from flags or its defaults),
// which -o mustn't take for the user's.
func (v *Values) Baseline() { clear(v.byUser) }

// SetStartup sets a scalar option's startup value, as a command-line
// flag gives one (-prefix, -mouse): it replaces whatever was set, isn't
// the user's for -o, and is what -u goes back to, rather than the
// default.
func (v *Values) SetStartup(name, value string) error {
	d, err := Lookup(name)
	if err != nil {
		return err
	}
	if d.Array || d.Class == User {
		return fmt.Errorf("no startup value for %s", name)
	}
	nv, err := check(d, value)
	if err != nil {
		return err
	}
	v.start[d.Name] = nv
	delete(v.vals, d.Name)
	delete(v.byUser, d.Name)
	return nil
}

// dflt is d's value when nothing is set: its startup value, or default.
func (v *Values) dflt(d *Def) string {
	if v != nil {
		if s, ok := v.start[d.Name]; ok {
			return s
		}
	}
	return d.Default
}

// Flags are set-option's flags that change how a value is set.
type Flags struct {
	Append      bool // -a: append to a string or an array (name[N]: to that element)
	Unset       bool // -u: back to the default (a user option is removed; name[N] removes element N)
	OnlyIfUnset bool // -o: fail if the user has set the option
	Quiet       bool // -q: no error for an unknown or ambiguous option
}

// Result is what Set did.
type Result struct {
	Def     *Def
	Changed bool   // the value is different now
	Refused string // why a supported option kept its value, or ""
	Ignored bool   // -q hid an unknown or ambiguous option
}

// maxIndex is the greatest array index tmux takes (measured: 2^32-1).
const maxIndex = 1<<32 - 1

// target is what a set-option names: an option, and for an array maybe
// one element.
type target struct {
	d        *Def
	full     string // as written, with any [N]
	index    uint64
	hasIndex bool
}

// resolve finds the option name names (Lookup), with an array element's
// [N], or returns set-option's error; ignored is -q hiding an unknown or
// ambiguous option.
func resolve(name string, quiet bool) (t target, ignored bool, err error) {
	t.full = name
	if i := strings.IndexByte(name, '['); i > 0 && strings.HasSuffix(name, "]") && !strings.HasPrefix(name, "@") {
		n, err := strconv.ParseUint(name[i+1:len(name)-1], 10, 64)
		if err != nil || n > maxIndex {
			// tmux's words for an index it can't read (measured).
			return t, false, fmt.Errorf("ambiguous option: %s", t.full)
		}
		name, t.index, t.hasIndex = name[:i], n, true
	}
	d, err := Lookup(name)
	if err != nil {
		if quiet {
			return t, true, nil
		}
		if t.hasIndex {
			err = fmt.Errorf("%s", strings.Replace(err.Error(), name, t.full, 1))
		}
		return t, false, err
	}
	if t.hasIndex && !d.Array {
		return t, false, fmt.Errorf("not an array: %s", t.full)
	}
	t.d = d
	return t, false, nil
}

// CheckSet is what set-option with these arguments can be judged on
// without any values: the option's name, and a value given for its type
// (check), or no value for an option that doesn't toggle ("empty
// value"). It is nil for -q's unknown option, -u, and a toggle, which
// depend on nothing more.
func CheckSet(name, value string, hasValue bool, f Flags) error {
	t, ignored, err := resolve(name, f.Quiet)
	if err != nil || ignored || f.Unset {
		return err
	}
	if !hasValue {
		if t.d.Type == Flag || t.d.Type == Choice && len(t.d.Choices) >= 2 {
			return nil // a toggle
		}
		return fmt.Errorf("empty value")
	}
	if f.Append && (t.d.Type == String || t.d.Type == Style) {
		return nil // appended to a value not known here
	}
	_, err = check(t.d, value)
	return err
}

// appendValue is set -a's new value: a string's added as it is, a
// style's after a comma, as tmux 3.8 joins them (measured: status-style
// bg=blue then -a fg=white is bg=blue,fg=white; status-left ab then -a
// cd is abcd).
func appendValue(d *Def, cur, add string) string {
	if d.Type == Style && cur != "" && add != "" {
		return cur + "," + add
	}
	return cur + add
}

// Set sets the option name (Lookup) to value, as set-option does;
// hasValue is false when no value was given, which toggles a flag (and
// a choice between its first two values: a choice at a later value
// stays), and is "empty value" for the others. A name may end in [N] for
// an array option's element N.
//
// -o fails only for an option the user has set (see Baseline), not one
// at its default: trex keeps one scope, so a default isn't a value
// someone set (tmux says "already set" for every option but a user
// option).
func (v *Values) Set(name, value string, hasValue bool, f Flags) (Result, error) {
	t, ignored, err := resolve(name, f.Quiet)
	if ignored {
		return Result{Ignored: true}, nil
	}
	if err != nil {
		return Result{}, err
	}
	d := t.d
	r := Result{Def: d}
	if f.OnlyIfUnset && v.byUser[d.Name] {
		return Result{}, fmt.Errorf("already set: %s", d.Name)
	}
	if d.Array {
		r, err = v.setArray(t, r, value, hasValue, f)
		if err == nil && !f.Unset {
			v.byUser[d.Name] = true
		}
		return r, err
	}
	cur, set := v.vals[d.Name]
	if !set {
		cur = v.dflt(d)
	}
	if f.Unset {
		if set {
			delete(v.vals, d.Name)
			delete(v.byUser, d.Name)
			r.Changed = cur != v.dflt(d) || d.Class == User
		}
		return r, nil
	}
	if !hasValue {
		switch {
		case d.Type == Flag:
			value = "off"
			if cur == "off" {
				value = "on"
			}
		case d.Type == Choice && len(d.Choices) >= 2:
			switch cur {
			case d.Choices[0]:
				value = d.Choices[1]
			case d.Choices[1]:
				value = d.Choices[0]
			default:
				return r, nil // tmux leaves a later choice as it is (measured)
			}
		default:
			return Result{}, fmt.Errorf("empty value")
		}
	}
	nv, err := check(d, value)
	if err != nil {
		return Result{}, err
	}
	if d.Refuse != nil {
		if why := d.Refuse(nv); why != "" {
			r.Refused = why
			return r, nil
		}
	}
	if f.Append && (d.Type == String || d.Type == Style) {
		nv = appendValue(d, cur, nv)
	}
	r.Changed = nv != cur || d.Class == User && !set
	v.vals[d.Name] = nv
	v.byUser[d.Name] = true
	return r, nil
}

// setArray is Set for an array option, as tmux 3.8 does it (measured):
// a value replaces the array with that one element; name[N] sets element
// N, and with -a appends to it (a string element; any other is
// replaced); -a without an index sets the first free index; -u removes
// the array (back to its default) or element N. Element values pass the
// option's type check. Setting an element is O(1): the array isn't
// copied, but for the first change of a default one.
func (v *Values) setArray(t target, r Result, value string, hasValue bool, f Flags) (Result, error) {
	d := t.d
	if f.Unset && !t.hasIndex {
		if _, set := v.arrays[d.Name]; set {
			delete(v.arrays, d.Name)
			delete(v.byUser, d.Name)
			r.Changed = true
		}
		return r, nil
	}
	if !f.Unset {
		if !hasValue {
			return Result{}, fmt.Errorf("empty value")
		}
		nv, err := check(d, value)
		if err != nil {
			return Result{}, err
		}
		value = nv
	}
	if _, ok := v.elems(d)[t.index]; f.Unset && !ok {
		return r, nil
	}
	a := v.mutable(d)
	switch {
	case f.Unset:
		if _, ok := a.elems[t.index]; ok {
			delete(a.elems, t.index)
			a.free = min(a.free, t.index)
			r.Changed = true
		}
	case t.hasIndex:
		old, ok := a.elems[t.index]
		nv := value
		if f.Append && ok && (d.Type == String || d.Type == Style) {
			nv = appendValue(d, old, value)
		}
		a.elems[t.index] = nv
		r.Changed = !ok || old != nv
	case f.Append:
		// tmux 3.8 (measured) appends each comma-separated part, the
		// empty ones dropped: set -ga terminal-overrides ",x:Tc" adds x:Tc.
		for _, part := range strings.Split(value, ",") {
			if part == "" {
				continue
			}
			for {
				if a.free > maxIndex {
					return Result{}, fmt.Errorf("ambiguous option: %s[%d]", d.Name, a.free)
				}
				if _, used := a.elems[a.free]; !used {
					break
				}
				a.free++
			}
			a.elems[a.free] = part
			a.free++
			r.Changed = true
		}
	default:
		r.Changed = len(a.elems) != 1 || a.elems[0] != value
		clear(a.elems)
		a.elems[0], a.free = value, 1
	}
	return r, nil
}

// mutable returns d's set array, made from its default the first time.
func (v *Values) mutable(d *Def) *array {
	if a, ok := v.arrays[d.Name]; ok {
		return a
	}
	a := &array{elems: make(map[uint64]string, len(d.Defaults))}
	for i, s := range d.Defaults {
		a.elems[uint64(i)] = s
	}
	v.arrays[d.Name] = a
	return a
}

// elems returns an array option's elements by index, not to be changed:
// as set, or its default's.
func (v *Values) elems(d *Def) map[uint64]string {
	if v != nil {
		if a, ok := v.arrays[d.Name]; ok {
			return a.elems
		}
	}
	e := make(map[uint64]string, len(d.Defaults))
	for i, s := range d.Defaults {
		e[uint64(i)] = s
	}
	return e
}

// check validates value for d and returns it as stored: a flag as on or
// off, a number in decimal, a key by its canonical name.
func check(d *Def, value string) (string, error) {
	switch d.Type {
	case Flag:
		switch strings.ToLower(value) {
		case "on", "yes", "1":
			return "on", nil
		case "off", "no", "0":
			return "off", nil
		}
		return "", fmt.Errorf("bad value: %s", value)
	case Number:
		s := strings.TrimLeft(value, " \t")
		n, err := strconv.ParseInt(s, 10, 64)
		switch {
		case errors.Is(err, strconv.ErrRange) && strings.HasPrefix(s, "-"):
			return "", fmt.Errorf("value is too small: %s", value)
		case errors.Is(err, strconv.ErrRange):
			return "", fmt.Errorf("value is too large: %s", value)
		case err != nil:
			return "", fmt.Errorf("value is invalid: %s", value)
		case n < d.Min:
			return "", fmt.Errorf("value is too small: %s", value)
		case n > d.Max:
			return "", fmt.Errorf("value is too large: %s", value)
		}
		return strconv.FormatInt(n, 10), nil
	case Choice:
		if len(d.Choices) > 0 && !slices.Contains(d.Choices, value) {
			return "", fmt.Errorf("unknown value: %s", value)
		}
		return value, nil
	case Key:
		name, ok := KeyName(value)
		if !ok {
			return "", fmt.Errorf("bad key: %s", value)
		}
		return name, nil
	case Colour:
		// A format is judged when used, as tmux does (measured), but for
		// the options tmux words "bad colour" (status-bg, status-fg,
		// pane-colours), which refuse one (tmux 3.8, measured).
		if value == "" && d.EmptyOK || IsColour(value) || strings.Contains(value, "#{") && d.ColourMsg != "bad colour" {
			return value, nil
		}
		return "", fmt.Errorf("%s: %s", d.ColourMsg, value)
	}
	return value, nil // "" too: a user option and a string take it (tmux 3.8, measured)
}

// KeyName returns the canonical name (keys.Name) of the key named s, in
// any spelling keys.Parse takes, as a hexadecimal code point (0x41), or
// None (any case) for no key, which it returns as "None". DEL and the C1
// control characters (0x7f to 0x9f) are refused.
func KeyName(s string) (string, bool) {
	if strings.EqualFold(s, "none") {
		return "None", true
	}
	if len(s) > 2 && (s[:2] == "0x" || s[:2] == "0X") {
		n, err := strconv.ParseUint(s[2:], 16, 32)
		if err != nil || n > 0x10ffff || n >= 0xd800 && n <= 0xdfff || n < 0x20 {
			return "", false
		}
		s = string(rune(n))
	}
	// DEL and the C1 controls are no key a terminal sends as text.
	if r, n := utf8.DecodeRuneInString(s); n == len(s) && r >= 0x7f && r <= 0x9f {
		return "", false
	}
	k, err := keys.Parse(s)
	if err != nil {
		return "", false
	}
	return keys.Name(k), true
}

// mustDef returns the option named name exactly; it panics on a name trex
// doesn't know, which is a programming error.
func mustDef(name string) *Def {
	if strings.HasPrefix(name, "@") {
		return &Def{Name: name, Class: User}
	}
	d := byName[name]
	if d == nil {
		panic("options: no option " + name)
	}
	return d
}

// String returns the option's value; an array's elements in index order
// joined with newlines; a user option's, or "" if it isn't set.
func (v *Values) String(name string) string {
	d := mustDef(name)
	if d.Array {
		return strings.Join(v.Array(name), "\n")
	}
	if v != nil {
		if s, ok := v.vals[name]; ok {
			return s
		}
	}
	if d.Class == User {
		return ""
	}
	return v.dflt(d)
}

// Flag reports whether a flag option is on.
func (v *Values) Flag(name string) bool { return v.String(name) == "on" }

// Number returns a number option's value.
func (v *Values) Number(name string) int64 {
	n, _ := strconv.ParseInt(v.String(name), 10, 64)
	return n
}

// Array returns an array option's elements in index order.
func (v *Values) Array(name string) []string {
	e := v.elems(mustDef(name))
	out := make([]string, 0, len(e))
	for _, i := range slices.Sorted(maps.Keys(e)) {
		out = append(out, e[i])
	}
	return out
}

// IsSet reports whether the option has been set (not left at, or reset
// to, its default).
func (v *Values) IsSet(name string) bool {
	if v == nil {
		return false
	}
	_, scalar := v.vals[name]
	_, array := v.arrays[name]
	return scalar || array
}

// colourForm is the colours tmux's man page documents (tmux(1), STYLES,
// fg=colour): black, red, green, yellow, blue, magenta, cyan, white;
// their bright variants (brightred...); colour0 to colour255; default;
// terminal; or a hexadecimal RGB string such as #ffffff.
var colourForm = regexp.MustCompile(`^(?i:default|terminal|(bright)?(black|red|green|yellow|blue|magenta|cyan|white)|colour([0-9]|[1-9][0-9]|1[0-9][0-9]|2[0-4][0-9]|25[0-5])|#[0-9a-f]{6})$`)

// colourName is what an X11-style colour name is made of.
var colourName = regexp.MustCompile(`^[A-Za-z0-9 ]+$`)

// IsColour reports whether trex takes s as a colour: a form tmux's man
// page documents (colourForm), or anything else made only of letters,
// digits and spaces, as an X11 colour name is (orange, light grey).
// Named colours are not verified: tmux takes many more names than its
// man page lists, trex has no list of them it may use, and no colour
// option does anything in trex, so a misspelt name is kept rather than
// refused. Punctuation (bright-red, #fff) is refused, as tmux does.
func IsColour(s string) bool {
	return colourForm.MatchString(s) || colourName.MatchString(s)
}

// Elem is an array option's element.
type Elem struct {
	Index uint64
	Value string
}

// Elems returns an array option's elements in index order.
func (v *Values) Elems(name string) []Elem {
	e := v.elems(mustDef(name))
	out := make([]Elem, 0, len(e))
	for _, i := range slices.Sorted(maps.Keys(e)) {
		out = append(out, Elem{i, e[i]})
	}
	return out
}

// UserNames returns the user options set, sorted.
func (v *Values) UserNames() []string {
	var names []string
	if v != nil {
		for n := range v.vals {
			if strings.HasPrefix(n, "@") {
				names = append(names, n)
			}
		}
	}
	slices.Sort(names)
	return names
}
