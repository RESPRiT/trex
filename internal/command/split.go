// Package command parses and runs trex's tmux-style commands: the command
// line syntax (tmux's cmd-parse.y), flag templates (arguments.c), the
// command registry (cmd.c), and key tables (key-bindings.c).
//
// It knows nothing about the client: handlers receive it as a type
// parameter, so key bindings, the : prompt, and config files all run
// commands through the same Registry.
package command

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Split splits src into commands, each an argv, using tmux's quoting rules:
// words are separated by spaces and tabs, ' quotes literally, " quotes with
// backslash escapes, a word starting with # comments out the rest of the
// line, and an unquoted ; or newline ends a command (\; is a literal ;).
// A backslash before a newline joins the lines, in single quotes too.
// Empty commands are dropped. A { at the start of a word begins a block
// of commands, up to its matching unquoted }, which becomes one word
// holding their source (block); an unquoted } anywhere else is a syntax
// error, as in tmux. Nothing is expanded: SplitExpand expands ~ and
// $VAR as tmux does.
func Split(src string) ([][]string, error) { return SplitExpand(src, nil) }

// Expand is how SplitExpand expands what tmux expands as it parses: Var
// looks a variable up ($NAME, ${NAME}; an unset one is empty), Home a
// user's home directory ("" for the user's own; ~, ~user). Limit, if set,
// is how many bytes expansion may still write, shared by every scan
// given it; past it a command fails.
type Expand struct {
	Var   func(name string) (string, bool)
	Home  func(user string) (string, bool)
	Limit *int
}

// SplitExpand is Split with e's expansion, as tmux expands while parsing
// (measured, in a file and at its prompt alike): $NAME and ${NAME} bare
// and inside double quotes, never in single quotes; ~ or ~user at the
// start of a word, or at the start of a double-quoted word, when the
// name is followed by / or the word's end. A $ not followed by a name
// or { stays a $; a ${ that doesn't close on a name is "invalid
// environment variable", and ~user for no such user a syntax error, as
// in tmux. With e nil it is Split.
func SplitExpand(src string, e *Expand) ([][]string, error) {
	sc := &scanner{src: src, line: 1, exp: e}
	var cmds [][]string
	for {
		argv, _, err := sc.command(false)
		if err != nil {
			return nil, err
		}
		if argv == nil {
			return cmds, nil
		}
		cmds = append(cmds, argv)
	}
}

// maxWord is the most bytes a word may expand to: a longer one fails its
// command.
const maxWord = 1 << 20

// SyntaxError is a splitting error, at a line of the source (from 1).
type SyntaxError struct {
	Line int
	Msg  string
}

func (e *SyntaxError) Error() string { return e.Msg }

// CommandError is an error in one command (a word too long): the source
// around it splits, so a config reports it and goes on.
type CommandError struct {
	Line int
	Msg  string
}

func (e *CommandError) Error() string { return e.Msg }

// scanState is where a byte of a command line is, as Split reads it.
type scanState byte

const (
	scanPlain   scanState = iota // outside quotes (a quote mark itself included)
	scanSingle                   // inside '...'
	scanDouble                   // inside "..."
	scanComment                  // in a # comment
	scanEscaped                  // after a backslash: a character taken as it is
)

// structureExpand expands nothing anyone sees, for a scan that needs only
// the structure the expanding scan finds (${NAME} read as one, not as a
// $ and a block).
var structureExpand = &Expand{
	Var:  func(string) (string, bool) { return "", true },
	Home: func(string) (string, bool) { return "", true },
}

// scanStates returns the state of each byte of src, as SplitExpand reads
// it. A byte after an error (an unterminated quote) is plain.
func scanStates(src string) []scanState {
	st := make([]scanState, len(src))
	sc := &scanner{src: src, line: 1, st: st, exp: structureExpand}
	for {
		argv, _, err := sc.command(false)
		if _, cmdErr := err.(*CommandError); (err != nil && !cmdErr) || argv == nil && err == nil {
			return st
		}
	}
}

// targetTokens are the {name} target tokens tmux's manual lists (tmux(1),
// COMMANDS): at a word's start, trex reads one as a word, not a block.
var targetTokens = map[string]bool{
	"start": true, "end": true, "last": true, "next": true, "previous": true, "current": true, "mouse": true,
	"top": true, "bottom": true, "left": true, "right": true, "top-left": true, "top-right": true,
	"bottom-left": true, "bottom-right": true, "up-of": true, "down-of": true, "left-of": true, "right-of": true,
	"active": true, "marked": true,
}

// scanner reads commands from src: Split's machinery, one command at a
// time, so a config's assignments and directives (ParseConfig) can come
// between them.
type scanner struct {
	src    string
	i      int
	line   int         // the line src[i] is on
	st     []scanState // if not nil, each byte's state is recorded
	exp    *Expand
	depth  int   // blocks open
	cmdErr error // the command being read failed (CommandError), but splits
	// blocks, if not nil, gets the source span of each outermost block's
	// content (its word).
	blocks *[][2]int
}

func (sc *scanner) mark(from, to int, s scanState) {
	if sc.st != nil {
		for k := max(from, 0); k < min(to, len(sc.st)); k++ {
			sc.st[k] = s
		}
	}
}

func (sc *scanner) errorf(format string, args ...any) error {
	return &SyntaxError{Line: sc.line, Msg: fmt.Sprintf(format, args...)}
}

// errBlockEnd is command's report that an unquoted } ended the block
// being read.
var errBlockEnd = errors.New("}")

// isLetter reports whether c is an ASCII letter.
func isLetter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }

// command reads the next non-empty command: its argv (nil at the end of
// src, or of the block being read) and the line its first word is on.
// A *CommandError comes with an argv: the command failed, the source
// around it didn't. With directives, a % and a letter at a word's start
// (unquoted, outside a block) is a directive, as tmux reads one anywhere
// on a line: it ends the command before it, and comes back alone as
// {"%if", condition}, {"%elif", condition}, {"%else"}, {"%endif"} or
// {"%hidden"}; another name is a syntax error.
func (sc *scanner) command(directives bool) (argv []string, line int, err error) {
	var (
		word   strings.Builder
		inWord bool // a word has started, even if empty ("")
		open   int  // { written into the word, their } to come
	)
	sc.cmdErr = nil
	endWord := func() {
		if inWord {
			if word.Len() > maxWord && sc.cmdErr == nil {
				sc.cmdErr = &CommandError{Line: line, Msg: fmt.Sprintf("a word longer than %d bytes", maxWord)}
			}
			argv = append(argv, word.String())
			word.Reset()
			inWord, open = false, 0
		}
	}
	done := func() ([]string, int, error) {
		if sc.cmdErr != nil {
			return argv, line, sc.cmdErr
		}
		return argv, line, nil
	}
	src := sc.src
	for sc.i < len(src) {
		ch := src[sc.i]
		if len(argv) == 0 && !inWord {
			line = sc.line
		}
		switch {
		case ch == ' ' || ch == '\t' || ch == '\r':
			endWord()
			sc.i++
		case ch == '\n':
			endWord()
			sc.i++
			sc.line++
			if len(argv) > 0 {
				return done()
			}
		case ch == ';':
			endWord()
			sc.i++
			if len(argv) > 0 {
				return done()
			}
		case ch == '%' && directives && !inWord && sc.depth == 0 && sc.i+1 < len(src) && isLetter(src[sc.i+1]):
			if len(argv) > 0 {
				return done() // the directive ends this command
			}
			return sc.directive()
		case ch == '#' && !inWord:
			start := sc.i
			for sc.i < len(src) && src[sc.i] != '\n' {
				if src[sc.i] == '\\' {
					if n := newline(src[sc.i+1:]); n > 0 {
						sc.i += 1 + n // continuation, in a comment too (tmux(1))
						sc.line++
						continue
					}
				}
				sc.i++
			}
			sc.mark(start, sc.i, scanComment)
		case ch == '{' && !inWord:
			if end := strings.IndexByte(src[sc.i:], '}'); end > 1 && targetTokens[src[sc.i+1:sc.i+end]] {
				word.WriteString(src[sc.i : sc.i+end+1]) // {end}: a target, a word
				inWord = true
				sc.i += end + 1
				continue
			}
			sc.i++
			w, err := sc.block()
			if err != nil {
				return nil, line, err
			}
			word.WriteString(w)
			inWord = true
		case ch == '{':
			word.WriteByte(ch) // mid-word: a {, its } to come in the word
			open++
			sc.i++
		case ch == '}' && open > 0:
			word.WriteByte(ch)
			open--
			sc.i++
		case ch == '}':
			if sc.depth == 0 {
				return nil, line, sc.errorf("syntax error (an unquoted } outside a block)")
			}
			endWord()
			if len(argv) > 0 {
				return done() // the } is read again, ending the block
			}
			sc.i++
			return nil, line, errBlockEnd
		case ch == '\'':
			if err := sc.single(&word); err != nil {
				return nil, line, err
			}
			inWord = true
		case ch == '"':
			first := !inWord
			inWord = true
			if err := sc.double(&word, first); err != nil {
				return nil, line, err
			}
		case ch == '\\':
			if n := newline(src[sc.i+1:]); n > 0 {
				sc.i += 1 + n // continuation: not part of a word
				sc.line++
				continue
			}
			n, err := escape(src[sc.i+1:], &word)
			if err != nil {
				return nil, line, sc.errorf("%v", err)
			}
			sc.mark(sc.i+1, sc.i+1+n, scanEscaped)
			inWord = true
			sc.i += 1 + n
		case ch == '$' && sc.exp != nil:
			n, err := sc.variable(&word)
			if err != nil {
				return nil, line, err
			}
			sc.i += n
			inWord = true
		case ch == '~' && sc.exp != nil && !inWord:
			n, err := sc.tilde(&word, false)
			if err != nil {
				return nil, line, err
			}
			sc.i += n
			inWord = true
		default:
			word.WriteByte(ch)
			inWord = true
			sc.i++
		}
	}
	endWord()
	if sc.depth > 0 && len(argv) == 0 {
		return nil, line, sc.errorf("syntax error (an unterminated {)")
	}
	return done()
}

// single reads a '...' at src[i] into w. A backslash before a newline
// joins the lines, in single quotes too; an unterminated quote is
// reported at the line it opened.
func (sc *scanner) single(w *strings.Builder) error {
	opened := sc.line
	src := sc.src
	for sc.i++; sc.i < len(src); sc.i++ {
		c := src[sc.i]
		if c == '\'' {
			sc.i++
			return nil
		}
		if c == '\r' && sc.i+1 < len(src) && src[sc.i+1] == '\n' {
			continue // CR LF in quotes is LF, as on a line
		}
		if c == '\\' {
			if n := newline(src[sc.i+1:]); n > 0 {
				sc.i += n
				sc.line++
				continue
			}
		}
		if c == '\n' {
			sc.line++
		}
		sc.mark(sc.i, sc.i+1, scanSingle)
		w.WriteByte(c)
	}
	return &SyntaxError{Line: opened, Msg: "unterminated single quote"}
}

// double reads a "..." at src[i] into w, first if it starts its word: its
// escapes (\ooo octal among them), $VAR, and ~ at the word's start. An
// unterminated quote is reported at the line it opened.
func (sc *scanner) double(w *strings.Builder, first bool) error {
	opened := sc.line
	src := sc.src
	for sc.i++; sc.i < len(src); {
		c := src[sc.i]
		if c == '"' {
			sc.i++
			return nil
		}
		sc.mark(sc.i, sc.i+1, scanDouble)
		switch {
		case c == '\\':
			if n := newline(src[sc.i+1:]); n > 0 {
				sc.i += 1 + n
				sc.line++
				continue
			}
			n, err := escape(src[sc.i+1:], w)
			if err != nil {
				return sc.errorf("%v", err)
			}
			sc.mark(sc.i+1, sc.i+1+n, scanEscaped)
			sc.i += 1 + n
		case c == '$' && sc.exp != nil:
			n, err := sc.variable(w)
			if err != nil {
				return err
			}
			sc.i += n
		case c == '~' && sc.exp != nil && first && w.Len() == 0:
			n, err := sc.tilde(w, true)
			if err != nil {
				return err
			}
			sc.i += n
		case c == '\r' && sc.i+1 < len(src) && src[sc.i+1] == '\n':
			sc.i++ // CR LF in quotes is LF, as on a line
		default:
			if c == '\n' {
				sc.line++
			}
			w.WriteByte(c)
			sc.i++
		}
	}
	return &SyntaxError{Line: opened, Msg: "unterminated double quote"}
}

// directive reads a directive at src[i]: % and its name, and for %if and
// %elif the condition, one word read as a format (a #{...} in it is no
// comment; quotes and $VAR as in any word).
func (sc *scanner) directive() ([]string, int, error) {
	line := sc.line
	start := sc.i
	sc.i++
	for sc.i < len(sc.src) && isLetter(sc.src[sc.i]) {
		sc.i++
	}
	name := sc.src[start:sc.i]
	switch name {
	case "%else", "%endif", "%hidden":
		return []string{name}, line, nil
	case "%if", "%elif":
		cond, err := sc.condition()
		if err != nil {
			return nil, line, err
		}
		return []string{name, cond}, line, nil
	}
	return nil, line, sc.errorf("syntax error (unknown directive %s)", name)
}

// condition reads a %if's format: the next word, where #{...} (nested)
// is part of the word rather than a comment.
func (sc *scanner) condition() (string, error) {
	src := sc.src
	for sc.i < len(src) && (src[sc.i] == ' ' || src[sc.i] == '\t') {
		sc.i++
	}
	var w strings.Builder
	started := false
	for sc.i < len(src) {
		c := src[sc.i]
		switch {
		case c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == ';':
			if !started {
				return "", sc.errorf("syntax error (%%if takes a format)")
			}
			return w.String(), nil
		case c == '#' && sc.i+1 < len(src) && src[sc.i+1] == '{':
			depth := 0
			for sc.i < len(src) {
				if src[sc.i] == '#' && sc.i+1 < len(src) && src[sc.i+1] == '{' {
					depth++
					w.WriteString("#{")
					sc.i += 2
					continue
				}
				if src[sc.i] == '}' {
					depth--
				}
				if src[sc.i] == '\n' {
					return "", sc.errorf("syntax error (an unterminated format)")
				}
				w.WriteByte(src[sc.i])
				sc.i++
				if depth == 0 {
					break
				}
			}
		case c == '#':
			if !started {
				return "", sc.errorf("syntax error (%%if takes a format)")
			}
			return w.String(), nil
		case c == '\'':
			if err := sc.single(&w); err != nil {
				return "", err
			}
		case c == '"':
			if err := sc.double(&w, !started); err != nil {
				return "", err
			}
		case c == '$' && sc.exp != nil:
			n, err := sc.variable(&w)
			if err != nil {
				return "", err
			}
			sc.i += n
		case c == '\\':
			n, err := escape(src[sc.i+1:], &w)
			if err != nil {
				return "", sc.errorf("%v", err)
			}
			sc.i += 1 + n
		default:
			w.WriteByte(c)
			sc.i++
		}
		started = true
	}
	if !started {
		return "", sc.errorf("syntax error (%%if takes a format)")
	}
	return w.String(), nil
}

// maxBlockDepth is how deep { } blocks may nest.
const maxBlockDepth = 64

// block reads a { block, after its {, up to and past its }, and returns
// its source as one word, blanks at either end dropped: bind-key and
// if-shell parse it as a command line when they run it, as a config file
// (so %if and assignments in it are read then), as tmux parses a block.
// Its commands are read here only to find its end, and nothing in them is
// expanded yet (so a variable set later in the same file is seen; tmux
// sees the value at the block).
func (sc *scanner) block() (string, error) {
	if sc.depth >= maxBlockDepth {
		return "", sc.errorf("syntax error (blocks nested more than %d deep)", maxBlockDepth)
	}
	sc.depth++
	exp := sc.exp
	sc.exp = nil
	defer func() { sc.depth--; sc.exp = exp }()
	start := sc.i
	for {
		argv, _, err := sc.command(false)
		if err == errBlockEnd {
			if sc.blocks != nil && sc.depth == 1 {
				*sc.blocks = append(*sc.blocks, [2]int{start, sc.i - 1})
			}
			return strings.TrimSpace(sc.src[start : sc.i-1]), nil
		}
		if _, ok := err.(*CommandError); err != nil && !ok {
			return "", err
		}
		if argv == nil && err == nil {
			return "", sc.errorf("syntax error (an unterminated {)")
		}
	}
}

// expanded writes v, an expansion, into w, within the Limit.
func (sc *scanner) expanded(w *strings.Builder, v string) {
	if l := sc.exp.Limit; l != nil {
		if *l -= len(v); *l < 0 {
			if sc.cmdErr == nil {
				sc.cmdErr = &CommandError{Line: sc.line, Msg: "too much expanded"}
			}
			return
		}
	}
	if w.Len()+len(v) > maxWord+1 {
		v = v[:max(0, maxWord+1-w.Len())] // endWord reports it
	}
	w.WriteString(v)
}

// variable expands the $NAME or ${NAME} at src[i] into w and returns the
// bytes it took; a $ followed by neither a name nor { is written as it
// is; a ${ not closed by } after a name is tmux's "invalid environment
// variable".
func (sc *scanner) variable(w *strings.Builder) (int, error) {
	rest := sc.src[sc.i+1:]
	name, n := "", 0
	if strings.HasPrefix(rest, "{") {
		end := 1
		for end < len(rest) && (rest[end] == '_' || isLetter(rest[end]) || end > 1 && rest[end] >= '0' && rest[end] <= '9') {
			end++
		}
		if end == 1 || end >= len(rest) || rest[end] != '}' {
			return 0, sc.errorf("invalid environment variable")
		}
		name, n = rest[1:end], end+1
	} else {
		for n < len(rest) && (rest[n] == '_' || isLetter(rest[n]) || n > 0 && rest[n] >= '0' && rest[n] <= '9') {
			n++
		}
		if n == 0 {
			w.WriteByte('$')
			return 1, nil
		}
		name = rest[:n]
	}
	if sc.exp.Var != nil {
		if v, ok := sc.exp.Var(name); ok {
			sc.expanded(w, v)
		}
	}
	return 1 + n, nil
}

// IsName reports whether s is a variable's name, as NAME=value takes it.
func IsName(s string) bool { return isName(s) }

// isName reports whether s is a variable's name.
func isName(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c == '_' || isLetter(c) || i > 0 && c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

// tilde expands the ~ or ~user at src[i], at a word's start, into w and
// returns the bytes it took: a name ends at /, or at the word's end (a
// blank, ;, newline, or, inQuotes, the closing "); ~ followed by anything
// else is written as it is. ~user for a user Home doesn't know is a
// syntax error, as in tmux; ~ with no home stays ~.
func (sc *scanner) tilde(w *strings.Builder, inQuotes bool) (int, error) {
	rest := sc.src[sc.i+1:]
	n := 0
	for n < len(rest) && rest[n] != '/' && !strings.ContainsRune(" \t\r\n;", rune(rest[n])) && !(inQuotes && rest[n] == '"') {
		if rest[n] == '\'' || rest[n] == '"' || rest[n] == '\\' || rest[n] == '$' || rest[n] == '{' || rest[n] == '}' {
			w.WriteByte('~')
			return 1, nil
		}
		n++
	}
	if sc.exp.Home != nil {
		if home, ok := sc.exp.Home(rest[:n]); ok {
			sc.expanded(w, home)
			return 1 + n, nil
		}
		if n > 0 {
			return 0, sc.errorf("syntax error (no user %s)", rest[:n])
		}
	}
	w.WriteByte('~')
	return 1, nil
}

// escape decodes the escape sequence that follows a backslash at the start
// of s, writes it to w, and returns how many bytes of s it used.
func escape(s string, w *strings.Builder) (int, error) {
	if s == "" {
		return 0, errors.New("trailing backslash")
	}
	if n := newline(s); n > 0 {
		return n, nil
	}
	if c := s[0]; c >= '0' && c <= '7' {
		// \ooo: three octal digits (tmux(1)), at most \377.
		if len(s) < 3 || s[1] < '0' || s[1] > '7' || s[2] < '0' || s[2] > '7' || c > '3' {
			return 0, errors.New("invalid octal escape")
		}
		w.WriteByte((c-'0')<<6 | (s[1]-'0')<<3 | (s[2] - '0'))
		return 3, nil
	}
	switch c := s[0]; c {
	case 'a':
		w.WriteByte('\a')
	case 'b':
		w.WriteByte('\b')
	case 'e':
		w.WriteByte(0x1b)
	case 'f':
		w.WriteByte('\f')
	case 'n':
		w.WriteByte('\n')
	case 'r':
		w.WriteByte('\r')
	case 's':
		w.WriteByte(' ')
	case 't':
		w.WriteByte('\t')
	case 'v':
		w.WriteByte('\v')
	case 'u', 'U':
		n := 4
		if c == 'U' {
			n = 8
		}
		if len(s) < 1+n {
			return 0, fmt.Errorf("invalid \\%c escape", c)
		}
		v, err := strconv.ParseUint(s[1:1+n], 16, 32)
		if err != nil || v > 0x10ffff || v >= 0xd800 && v <= 0xdfff {
			return 0, fmt.Errorf("invalid \\%c escape: %s", c, s[1:1+n])
		}
		w.WriteRune(rune(v))
		return 1 + n, nil
	default:
		w.WriteByte(c) // \\, \", \', \;, \#, \<space>, ...
	}
	return 1, nil
}

// newline returns the length of the line ending at the start of s, or 0.
func newline(s string) int {
	switch {
	case strings.HasPrefix(s, "\n"):
		return 1
	case strings.HasPrefix(s, "\r\n"):
		return 2
	}
	return 0
}

// quote returns s quoted so that Split reads it back as one word, and
// SplitExpand expands nothing in it.
func quote(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\r\n;#'\"\\${}~") {
		return s
	}
	if !strings.ContainsAny(s, "'\r\n") {
		return "'" + s + "'"
	}
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\r", `\r`, "$", `\$`, "~", `\~`)
	return `"` + r.Replace(s) + `"`
}
