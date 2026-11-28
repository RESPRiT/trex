package command

import (
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// Reparse is what a command parses again of its positional arguments
// when it runs (Spec.Reparses): indexes into Args.Positional.
type Reparse struct {
	Lines     []int // command lines: if-shell's commands, bind-key's one command word
	Words     int   // from this index on, the arguments are commands' words (bind-key's several); -1 for none
	Templates []int // command-prompt templates, with placeholders of their own
}

// Nest is a command's Reparse for an argv as written, in argv indexes:
// Site for a command that parses arguments again; First, the first argv
// index parsed again, before which an argument may be a flag, a key or a
// condition; Dash, the argv index of a -- ending the flags (-1 for none);
// Unknown for a site whose arguments don't parse as written.
type Nest struct {
	Reparse
	Site    bool
	First   int
	Dash    int
	Unknown bool
}

// Nesting gives an argv's Nest (Registry.Nesting).
type Nesting func(argv []string) Nest

// Nesting is argv's Nest from its command's Spec.Reparses.
func (r *Registry[C]) Nesting(argv []string) Nest {
	n := Nest{Reparse: Reparse{Words: -1}, First: len(argv), Dash: -1}
	s, err := r.Lookup(argv[0])
	if err != nil || s.Reparses == nil {
		return n
	}
	n.Site = true
	a, err := s.Parse(argv[1:])
	if err != nil {
		n.Unknown = true
		return n
	}
	off := len(argv) - len(a.Positional)
	for i := 1; i < off; i++ {
		if argv[i] == "--" {
			n.Dash = i
		}
	}
	rp := s.Reparses(a)
	for _, l := range rp.Lines {
		n.Lines = append(n.Lines, off+l)
		n.First = min(n.First, off+l)
	}
	for _, l := range rp.Templates {
		n.Templates = append(n.Templates, off+l)
		n.First = min(n.First, off+l)
	}
	if rp.Words >= 0 {
		n.Words = off + rp.Words
		n.First = min(n.First, n.Words)
	}
	return n
}

// placeholder is one %N, %%, %%% or %N% of a template, as ExpandTemplate
// finds them: where it is, the answer it takes (from 0), and whether it is
// bare (outside quotes) and so how ExpandTemplate quotes it.
type placeholder struct {
	start, end int
	arg        int
	bareQuote  byte // ExpandTemplate's quoting when bare: 0 raw, 'p' %%, '"' %%% and %N%
	bare       bool
}

// placeholders finds a template's placeholders as ExpandTemplate does:
// none in a comment or after a backslash; the k-th %% is answer k.
func placeholders(template string) []placeholder {
	states := scanStates(template)
	var ps []placeholder
	next := 0
	for i := 0; i < len(template); i++ {
		if template[i] != '%' || i+1 >= len(template) || states[i] == scanComment || states[i] == scanEscaped {
			continue
		}
		p := placeholder{start: i, bare: states[i] == scanPlain}
		j := i + 1
		switch d := template[j]; {
		case d >= '1' && d <= '9':
			p.arg = int(d - '1')
		case d == '%':
			p.arg = next
			next++
			p.bareQuote = 'p'
		default:
			continue
		}
		j++
		if j < len(template) && template[j] == '%' {
			p.bareQuote = '"'
			j++
		}
		p.end = j
		ps = append(ps, p)
		i = j - 1
	}
	return ps
}

// ExpandTemplateSafe is ExpandTemplate made safe for nesting. Wherever a
// placeholder sits inside quotes or { } blocks, at any depth of the
// command lines commands parse again when they run (Spec.Reparses:
// if-shell's commands, bind-key's command word or words), its answer
// reaches the command that finally takes it as exactly one argument (or
// part of one, with the text written around it), byte for byte,
// expanding nothing ($VAR, ~) and adding no command; and the answer can't
// change which arguments are parsed again. Where the answer becomes a
// whole command line by design, it reaches the command that runs it so
// (if -F 1 '%%': if-shell's commands are the answer).
//
// A placeholder bare in the template itself (no quotes, not inside an
// argument parsed again) is quoted exactly as ExpandTemplate quotes it
// (%% for single quotes, %%% and %N% for double, %N as it is: so %1 can
// make the answer the command line, and a bare %% answered a ; b runs
// both, as in tmux): a bare placeholder is a fragment of command line by
// design.
//
// Refused: a placeholder whose nesting can't be told (in a comment, in a
// variable's name, in a branch of %if, inside the arguments of a command
// that parses again but whose arguments don't parse as written), one in a
// nested command-prompt's template (whose own expansion would see it),
// one in a { } block given to a command that doesn't parse it again, one
// starting an argument of if-shell or bind-key where a flag, the key or
// the condition is read (before a --), and one ending a bind-key word
// (where a ; typed would end the command).
func ExpandTemplateSafe(template string, args []string, nest Nesting) (string, error) {
	ps := placeholders(template)
	if len(ps) == 0 {
		return template, nil
	}
	// Each placeholder becomes a word of capitals and digits, which no
	// quoting or escape changes (\Z is Z), to follow through the nesting:
	// a salt drawn at random each time, which no template can be written
	// to spell, and kept out of the template's own text.
	salt := markSalt()
	for strings.Contains(template, salt) {
		salt += "X"
	}
	mark := func(k int) string { return salt + strconv.Itoa(k) + "Q" }
	var b strings.Builder
	last := 0
	for k, p := range ps {
		b.WriteString(template[last:p.start])
		b.WriteString(mark(k))
		last = p.end
	}
	b.WriteString(template[last:])
	marked := b.String()
	// Every placeholder's encoding is worked out from the marked template,
	// which holds no answer, and the output is written in one pass over
	// the template: template text and encoded answers in turn. No text
	// holding an answer is searched or scanned again, at any level.
	var out strings.Builder
	last = 0
	for k, p := range ps {
		out.WriteString(template[last:p.start])
		last = p.end
		if p.arg >= len(args) {
			out.WriteString(template[p.start:p.end])
			continue
		}
		ctxs, err := nesting(marked, mark(k), nest, 0)
		if err != nil {
			return "", fmt.Errorf("template: %s (%s)", err, template[p.start:p.end])
		}
		if len(ctxs) == 1 && p.bare {
			writeArg(&out, args[p.arg], p.bareQuote)
			continue
		}
		// Inside out: the answer alone is encoded for each level, the
		// template's own text around it being written for its level.
		enc := args[p.arg]
		for i := len(ctxs) - 1; i >= 0; i-- {
			enc = encodeFor(enc, ctxs[i])
		}
		out.WriteString(enc)
	}
	out.WriteString(template[last:])
	return out.String(), nil
}

// markSalt is a placeholder mark's salt: 24 random capitals (about 112
// bits). Tests set it for marks they can spell.
var markSalt = func() string {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand doesn't fail
	}
	for i := range b {
		b[i] = 'A' + b[i]%26
	}
	return string(b)
}

// errSpelledMark is a template whose text, once parsed, reads as a mark.
var errSpelledMark = errors.New("text that reads as trex's placeholder mark")

// scanRaw is a place inside a { } block's source: what goes there goes on
// as it is, to be parsed when the block runs.
const scanRaw scanState = 255

// maxNesting is how many levels of parsing a placeholder is followed
// through.
const maxNesting = 16

// nesting follows mark through text and the arguments parsed again that
// hold it, returning its quoting at each level, outermost first.
func nesting(text, mark string, nest Nesting, depth int) ([]scanState, error) {
	if depth > maxNesting {
		return nil, fmt.Errorf("nested too deep")
	}
	// The salt keeps marks out of the template; a template whose quoting
	// spells a mark at an inner level can't tell which is the placeholder.
	pos := strings.Index(text, mark)
	switch {
	case pos < 0:
		return nil, fmt.Errorf("can't be placed")
	case strings.Count(text, mark) != 1:
		return nil, errSpelledMark
	}
	st := scanStates(text)[pos]
	if st == scanComment || st == scanEscaped {
		return nil, fmt.Errorf("can't be placed")
	}
	// Inside a { } block, the text goes on as it is written: the block's
	// word is its source, parsed when it runs.
	var spans [][2]int
	bs := &scanner{src: text, line: 1, exp: structureExpand, blocks: &spans}
	for {
		argv, _, err := bs.command(true)
		if _, cmdErr := err.(*CommandError); (err != nil && !cmdErr) || argv == nil && err == nil {
			break
		}
	}
	for _, sp := range spans {
		if pos >= sp[0] && pos < sp[1] {
			st = scanRaw
		}
	}
	cmds, err := ParseConfig(text, ConfOptions{Expand: structureExpand, Cond: func(string) (bool, error) { return true, nil }})
	if err != nil {
		return nil, fmt.Errorf("doesn't parse: %v", err)
	}
	// The mark once among the parsed words too: quotes or escapes in the
	// template could spell it (ZTREX\PH0Q), and the word holding it is
	// the one followed.
	var argv []string
	at, seen := -1, 0
	for _, cc := range cmds {
		for i, w := range cc.Argv {
			if n := strings.Count(w, mark); n > 0 {
				seen += n
				argv, at = cc.Argv, i
			}
		}
	}
	switch {
	case seen > 1:
		return nil, errSpelledMark
	case seen == 0:
		return nil, fmt.Errorf("can't be placed")
	}
	return nestingIn(argv, at, mark, st, nest, depth)
}

// nestingIn is nesting for the mark in argv[i], quoted st there.
func nestingIn(argv []string, i int, mark string, st scanState, nest Nesting, depth int) ([]scanState, error) {
	w := argv[i]
	n := nest(argv)
	switch {
	case n.Unknown:
		return nil, fmt.Errorf("in a %s whose arguments can't be told", argv[0])
	case n.Site && i < n.First && strings.HasPrefix(w, mark) && !(n.Dash >= 0 && n.Dash < i):
		// The answer could be a flag (or --) and move what is parsed again.
		return nil, fmt.Errorf("where %s reads a flag, a key or a condition", argv[0])
	case slices.Contains(n.Templates, i):
		return nil, fmt.Errorf("in a nested command-prompt's template")
	case slices.Contains(n.Lines, i) && w == mark:
		return []scanState{st}, nil // the answer is the command line
	case slices.Contains(n.Lines, i):
		inner, err := nesting(w, mark, nest, depth+1)
		if err != nil {
			return nil, err
		}
		return append([]scanState{st}, inner...), nil
	case st == scanRaw:
		return nil, fmt.Errorf("in a { } block %s doesn't parse again", argv[0])
	case n.Words >= 0 && i >= n.Words:
		if strings.HasSuffix(w, mark) {
			return nil, fmt.Errorf("ends a bind-key word")
		}
		// The words are commands themselves, at this level: the one
		// holding the mark, split at ; as bind-key splits them.
		sub, j := commandAt(argv[n.Words:], i-n.Words)
		if sub == nil {
			return nil, fmt.Errorf("can't be placed")
		}
		return nestingIn(sub, j, mark, st, nest, depth)
	}
	return []scanState{st}, nil
}

// commandAt is the command among bind-key's words holding words[i], split
// as ParseWords splits them, and i's index in it.
func commandAt(words []string, i int) ([]string, int) {
	var cur []string
	at := -1
	for k, w := range words {
		end := false
		switch {
		case w == ";":
			end = true
		case strings.HasSuffix(w, ";"):
			cur = append(cur, w[:len(w)-1])
			end = true
		default:
			cur = append(cur, w)
		}
		if k == i {
			at = len(cur) - 1
		}
		if end || k == len(words)-1 {
			if at >= 0 {
				return cur, at
			}
			cur = nil
		}
	}
	return nil, -1
}

// encodeFor writes s for where it goes: so that parsing it there gives s,
// one word or part of one, nothing expanded.
func encodeFor(s string, at scanState) string {
	switch at {
	case scanRaw:
		return s
	case scanSingle:
		return "'" + plainWord(s) + "'"
	case scanDouble:
		var b strings.Builder
		for i := 0; i < len(s); i++ {
			switch {
			case s[i] == '\r':
				b.WriteString(`\r`) // a CR before a LF would be dropped
			case strings.IndexByte("\\\"$~", s[i]) >= 0:
				b.WriteByte('\\')
				b.WriteByte(s[i])
			default:
				b.WriteByte(s[i])
			}
		}
		return b.String()
	}
	return plainWord(s)
}

// plainWord is s for a bare word: in single quotes, but for ' and \,
// which go outside them escaped (a \ in single quotes before a newline
// would join the lines), and CR, which goes in double quotes as \r (in
// quotes, a CR before a LF is dropped).
func plainWord(s string) string {
	if s == "" {
		return "''"
	}
	var b strings.Builder
	in := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '\'' || c == '\\' || c == '\r' {
			if in {
				b.WriteByte('\'')
				in = false
			}
			if c == '\r' {
				b.WriteString(`"\r"`) // a CR before a LF in quotes would be dropped
				continue
			}
			b.WriteByte('\\')
			b.WriteByte(c)
			continue
		}
		if !in {
			b.WriteByte('\'')
			in = true
		}
		b.WriteByte(c)
	}
	if in {
		b.WriteByte('\'')
	}
	return b.String()
}
