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
// A backslash before a newline joins the lines. Empty commands are dropped.
//
// Not supported: tmux's {} blocks, %if, ~ and $VAR expansion.
func Split(src string) ([][]string, error) { return split(src, nil) }

// scanState is where a byte of a command line is, as Split reads it.
type scanState byte

const (
	scanPlain   scanState = iota // outside quotes (a quote mark itself included)
	scanSingle                   // inside '...'
	scanDouble                   // inside "..."
	scanComment                  // in a # comment
	scanEscaped                  // after a backslash: a character taken as it is
)

// scanStates returns the state of each byte of src, as Split reads it. A
// byte after an error (an unterminated quote) is plain.
func scanStates(src string) []scanState {
	st := make([]scanState, len(src))
	split(src, st)
	return st
}

// split is Split, recording each byte's state in st if it isn't nil.
func split(src string, st []scanState) ([][]string, error) {
	mark := func(from, to int, s scanState) {
		if st != nil {
			for k := max(from, 0); k < min(to, len(st)); k++ {
				st[k] = s
			}
		}
	}
	var (
		cmds   [][]string
		argv   []string
		word   strings.Builder
		inWord bool // a word has started, even if empty ("")
	)
	endWord := func() {
		if inWord {
			argv = append(argv, word.String())
			word.Reset()
			inWord = false
		}
	}
	endCmd := func() {
		endWord()
		if len(argv) > 0 {
			cmds = append(cmds, argv)
			argv = nil
		}
	}

	for i := 0; i < len(src); i++ {
		ch := src[i]
		switch {
		case ch == ' ' || ch == '\t' || ch == '\r':
			endWord()
		case ch == '\n' || ch == ';':
			endCmd()
		case ch == '#' && !inWord:
			start := i
			for i < len(src) && src[i] != '\n' {
				i++
			}
			mark(start, i, scanComment)
			endCmd()
		case ch == '\'':
			end := strings.IndexByte(src[i+1:], '\'')
			if end < 0 {
				return nil, errors.New("unterminated single quote")
			}
			word.WriteString(src[i+1 : i+1+end])
			mark(i+1, i+1+end, scanSingle)
			inWord = true
			i += end + 1
		case ch == '"':
			inWord = true
			closed := false
			for i++; i < len(src); i++ {
				if src[i] == '"' {
					closed = true
					break
				}
				mark(i, i+1, scanDouble)
				if src[i] == '\\' {
					n, err := escape(src[i+1:], &word)
					if err != nil {
						return nil, err
					}
					mark(i+1, i+1+n, scanEscaped)
					i += n
					continue
				}
				word.WriteByte(src[i])
			}
			if !closed {
				return nil, errors.New("unterminated double quote")
			}
		case ch == '\\':
			if n := newline(src[i+1:]); n > 0 {
				i += n // continuation: not part of a word
				continue
			}
			n, err := escape(src[i+1:], &word)
			if err != nil {
				return nil, err
			}
			mark(i+1, i+1+n, scanEscaped)
			inWord = true
			i += n
		default:
			word.WriteByte(ch)
			inWord = true
		}
	}
	endCmd()
	return cmds, nil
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

// quote returns s quoted so that Split reads it back as one word.
func quote(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\r\n;#'\"\\") {
		return s
	}
	if !strings.ContainsAny(s, "'\r\n") {
		return "'" + s + "'"
	}
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\r", `\r`)
	return `"` + r.Replace(s) + `"`
}
