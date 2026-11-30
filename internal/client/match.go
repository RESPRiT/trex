package client

import (
	"errors"
	"fmt"
	"regexp"
	"regexp/syntax"
	"unicode"
)

// fnmatch reports whether s matches the shell pattern pat, as tmux's
// #{m:pattern,string} judges it (measured, tmux 3.8 on macOS): * matches
// any run of characters, / and a leading . included; ? one character;
// [...] one of a set, with ! or ^ first to negate it, ] first for
// itself, ranges (a reversed one matches nothing) and classes
// ([:digit:]; an unknown one matches nothing); \ makes the next character
// itself (a trailing one is itself). fold matches letters in any case,
// in ranges too but not in classes. An unclosed [ is an error: its
// meaning depends on the C library tmux runs on.
func fnmatch(pat, s string, fold bool) (bool, error) {
	p, t := []rune(pat), []rune(s)
	for i := 0; i < len(p); i++ {
		switch p[i] {
		case '\\':
			i++
		case '[':
			n := bracketLen(p[i:])
			if n < 0 {
				return false, errors.New("unclosed [ in pattern")
			}
			i += n - 1
		}
	}
	// Iterative matching, backtracking only to the last *: at most
	// len(p)*len(t) steps.
	pi, ti, starP, starT := 0, 0, -1, 0
	for ti < len(t) {
		if pi < len(p) {
			switch p[pi] {
			case '*':
				starP, starT = pi, ti
				pi++
				continue
			case '?':
				pi++
				ti++
				continue
			case '[':
				n := bracketLen(p[pi:])
				if inBracket(p[pi:pi+n], t[ti], fold) {
					pi += n
					ti++
					continue
				}
			default:
				c, n := p[pi], 1
				if c == '\\' && pi+1 < len(p) {
					c, n = p[pi+1], 2
				}
				if sameRune(c, t[ti], fold) {
					pi += n
					ti++
					continue
				}
			}
		}
		if starP < 0 {
			return false, nil
		}
		starT++
		pi, ti = starP+1, starT
	}
	for pi < len(p) && p[pi] == '*' {
		pi++
	}
	return pi == len(p), nil
}

// TODO: bracketLen and inBracket disagree on a range whose top is a
// class: #{m:[a-[:digit:]],:} gives 1 (the range a-[ then ":digit:]").
// Not measured against tmux.

// bracketLen is the length of the bracket expression at the start of p
// (p[0] is [), through its ], or -1 if none closes it.
func bracketLen(p []rune) int {
	j := 1
	if j < len(p) && (p[j] == '!' || p[j] == '^') {
		j++
	}
	if j < len(p) && p[j] == ']' {
		j++
	}
	for j < len(p) {
		switch {
		case p[j] == '[' && j+1 < len(p) && p[j+1] == ':':
			if k := classEnd(p, j+2); k >= 0 {
				j = k
				continue
			}
			j++
		case p[j] == '\\' && j+1 < len(p):
			j += 2
		case p[j] == ']':
			return j + 1
		default:
			j++
		}
	}
	return -1
}

// classEnd is the index after the :] that ends a class name starting at
// p[from], or -1 if there is none.
func classEnd(p []rune, from int) int {
	for k := from; k+1 < len(p); k++ {
		if p[k] == ':' && p[k+1] == ']' {
			return k + 2
		}
		if !unicode.IsLetter(p[k]) {
			return -1
		}
	}
	return -1
}

// inBracket reports whether r is in the bracket expression b, whole.
func inBracket(b []rune, r rune, fold bool) bool {
	b = b[1 : len(b)-1]
	neg := len(b) > 0 && (b[0] == '!' || b[0] == '^')
	if neg {
		b = b[1:]
	}
	in := false
	for j := 0; j < len(b); {
		if b[j] == '[' && j+1 < len(b) && b[j+1] == ':' {
			if k := classEnd(b, j+2); k >= 0 {
				if inClass(string(b[j+2:k-2]), r) {
					in = true
				}
				j = k
				continue
			}
		}
		lo := b[j]
		if lo == '\\' && j+1 < len(b) {
			j++
			lo = b[j]
		}
		j++
		hi := lo
		if j+1 < len(b) && b[j] == '-' {
			hi = b[j+1]
			if hi == '\\' && j+2 < len(b) {
				j++
				hi = b[j+1]
			}
			j += 2
		}
		if inRange(r, lo, hi) || fold && (inRange(unicode.ToLower(r), lo, hi) || inRange(unicode.ToUpper(r), lo, hi)) {
			in = true
		}
	}
	return in != neg
}

func inRange(r, lo, hi rune) bool { return lo <= r && r <= hi }

// inClass reports whether r is in the character class name.
func inClass(name string, r rune) bool {
	switch name {
	case "alnum":
		return unicode.IsLetter(r) || unicode.IsDigit(r)
	case "alpha":
		return unicode.IsLetter(r)
	case "blank":
		return r == ' ' || r == '\t'
	case "cntrl":
		return unicode.IsControl(r)
	case "digit":
		return r >= '0' && r <= '9'
	case "graph":
		return unicode.IsGraphic(r) && !unicode.IsSpace(r)
	case "lower":
		return unicode.IsLower(r)
	case "print":
		return unicode.IsPrint(r)
	case "punct":
		return unicode.IsPunct(r) || unicode.IsSymbol(r)
	case "space":
		return unicode.IsSpace(r)
	case "upper":
		return unicode.IsUpper(r)
	case "xdigit":
		return r >= '0' && r <= '9' || r >= 'a' && r <= 'f' || r >= 'A' && r <= 'F'
	}
	return false
}

func sameRune(a, b rune, fold bool) bool {
	return a == b || fold && unicode.ToLower(a) == unicode.ToLower(b)
}

// maxRegexBytes is the longest pattern #{m/r:...} takes: it is parsed
// and compiled before its cost is known, and at this length the largest
// program Go builds (\pL{1000} repeated, 28k instructions) compiles in
// about 7 ms (measured); a style's pattern is far shorter.
const maxRegexBytes = 256

// regexCompileWork is what compiling one instruction is charged, in
// match steps: measured, compiling (twice, below) takes about 0.5 µs an
// instruction, a match step 10 to 20 ns.
const regexCompileWork = 32

// regexMatch reports whether s matches the regular expression pat, for
// #{m/r:...}: Go's syntax, which takes POSIX extended expressions as
// tmux's regcomp does for the common cases. Before it matches, it charges
// *work the compiled program's size times (len(s) + regexCompileWork),
// what Go's matcher may take at worst, and refuses one past
// maxMatchWork, so a small pattern with a large program (a{1000})
// can't run long, nor many of them on short strings.
//
// TODO: the pattern is compiled again at each expansion, so for each
// frame from a status-style; a cache keyed by pattern would do.
// TODO: Go's regexp isn't POSIX ERE: back-references and some bracket
// forms differ, and a pattern Go refuses is an error where tmux gives 0.
func regexMatch(pat, s string, fold bool, work *int) (bool, error) {
	if len(pat) > maxRegexBytes {
		return false, fmt.Errorf("regular expression longer than %d bytes", maxRegexBytes)
	}
	if fold {
		pat = "(?i)" + pat
	}
	sre, err := syntax.Parse(pat, syntax.Perl)
	if err != nil {
		return false, err
	}
	prog, err := syntax.Compile(sre.Simplify())
	if err != nil {
		return false, err
	}
	if len(s) > maxMatchWork {
		*work = maxMatchWork + 1
	} else {
		*work += len(prog.Inst) * (len(s) + regexCompileWork)
	}
	if *work > maxMatchWork {
		return false, errMatchWork
	}
	re, err := regexp.Compile(pat)
	if err != nil {
		return false, err
	}
	return re.MatchString(s), nil
}
