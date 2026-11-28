package command

import (
	"fmt"
	"strings"
)

// ConfCmd is one command of a config file: its words, ~ and $VAR expanded,
// and the line it starts on (from 1); or, with Err, a command that failed
// as it was read (a word too long) while the rest of the file splits.
type ConfCmd struct {
	Argv []string
	Line int
	Err  error
}

// ConfOptions are what ParseConfig needs from its caller.
type ConfOptions struct {
	// Expand expands ~ and $VAR (SplitExpand). A variable assigned
	// earlier in the same source is seen, before Assign applies it.
	Expand *Expand
	// Cond judges a %if or %elif format. An error (a format trex can't
	// judge) runs none of the %if's branches, and goes to Skip.
	Cond func(format string) (bool, error)
	// Skip reports what ParseConfig leaves out, at a line: a %if whose
	// format can't be judged.
	Skip func(line int, msg string)
}

// ParseConfig parses a config file's source as tmux 3.8 parses one, as
// far as trex goes: commands as SplitExpand reads them (quotes, ;, {
// } blocks, continuations, comments, ~ and $VAR), with their lines;
// NAME=value statements and %hidden NAME=value, which become the
// command {"=", NAME, value} (AssignCommand), so they apply only if and
// when they run, and are seen by the lines after them in the same
// source as it is parsed; and %if, %elif, %else
// and %endif, read wherever a word starts (on one line too: %if 1 set -g
// @x y %endif), judged as they are read (Cond), so a branch sees the
// variables set before it, never the options the file's own commands set
// (they run later, as in tmux). A % followed by anything but a letter
// (%1, %%) starts an ordinary word. A leading byte order mark is dropped,
// and CR LF line ends are taken (tmux takes neither).
//
// A structural error (an unterminated quote or {, an unquoted } outside
// a block, an unknown %directive, an unbalanced %if, an escape or a
// ${...} that can't be read, ~user for no such user) is a *SyntaxError
// naming its line, and no command is returned: none of the file should
// run.
func ParseConfig(src string, o ConfOptions) ([]ConfCmd, error) {
	src = strings.TrimPrefix(src, "\uFEFF")
	// Assignments: seen by the lines after them as the source is parsed;
	// applied only by running their command.
	overlay := map[string]string{}
	var exp *Expand
	if o.Expand != nil {
		e := *o.Expand
		inner := o.Expand.Var
		e.Var = func(name string) (string, bool) {
			if v, ok := overlay[name]; ok {
				return v, true
			}
			if inner == nil {
				return "", false
			}
			return inner(name)
		}
		// ~ is $HOME, an assigned one included (without Home, ~ stays).
		if home := o.Expand.Home; home != nil {
			e.Home = func(user string) (string, bool) {
				if h, ok := overlay["HOME"]; ok && user == "" {
					return h, h != ""
				}
				return home(user)
			}
		}
		exp = &e
	}
	sc := &scanner{src: src, line: 1, exp: exp}
	type frame struct {
		active  bool // this branch runs
		taken   bool // a branch has run, or none may (an unjudged %if)
		parent  bool // the enclosing branch runs
		sawElse bool
	}
	var (
		cmds   []ConfCmd
		stack  []frame
		hidden bool // the statement after %hidden
	)
	active := func() bool { return len(stack) == 0 || stack[len(stack)-1].active }
	judge := func(line int, cond string) (ok, unjudged bool) {
		if o.Cond == nil {
			return false, true
		}
		ok, err := o.Cond(cond)
		if err != nil {
			if o.Skip != nil {
				o.Skip(line, fmt.Sprintf("%%if %s: %v: no branch run", cond, err))
			}
			return false, true
		}
		return ok, false
	}
	for {
		argv, line, err := sc.command(true)
		if ce, ok := err.(*CommandError); ok {
			if active() {
				cmds = append(cmds, ConfCmd{Argv: argv, Line: line, Err: ce})
			}
			continue
		}
		if err != nil {
			return nil, err
		}
		if argv == nil {
			break
		}
		syntax := func(msg string) error { return &SyntaxError{Line: line, Msg: "syntax error (" + msg + ")"} }
		if hidden {
			hidden = false
			n, v, ok := assignment(argv)
			if !ok {
				return nil, syntax("%hidden takes NAME=value")
			}
			if active() {
				overlay[n] = v
				cmds = append(cmds, ConfCmd{Argv: []string{AssignCommand, n, v}, Line: line})
			}
			continue
		}
		switch argv[0] {
		case "%if":
			f := frame{parent: active(), taken: true}
			if f.parent {
				ok, unjudged := judge(line, argv[1])
				f.active, f.taken = ok, ok || unjudged
			}
			stack = append(stack, f)
			continue
		case "%elif":
			if len(stack) == 0 || stack[len(stack)-1].sawElse {
				return nil, syntax("%elif without %if")
			}
			f := &stack[len(stack)-1]
			f.active = false
			if f.parent && !f.taken {
				ok, unjudged := judge(line, argv[1])
				f.active, f.taken = ok, ok || unjudged
			}
			continue
		case "%else":
			if len(stack) == 0 || stack[len(stack)-1].sawElse {
				return nil, syntax("%else without %if")
			}
			f := &stack[len(stack)-1]
			f.active, f.taken, f.sawElse = f.parent && !f.taken, true, true
			continue
		case "%endif":
			if len(stack) == 0 {
				return nil, syntax("%endif without %if")
			}
			stack = stack[:len(stack)-1]
			continue
		case "%hidden":
			hidden = true
			continue
		}
		if !active() {
			continue
		}
		if n, v, ok := assignment(argv); ok {
			overlay[n] = v
			cmds = append(cmds, ConfCmd{Argv: []string{AssignCommand, n, v}, Line: line})
			continue
		}
		cmds = append(cmds, ConfCmd{Argv: argv, Line: line})
	}
	if hidden {
		return nil, &SyntaxError{Line: sc.line, Msg: "syntax error (%hidden takes NAME=value)"}
	}
	if len(stack) > 0 {
		return nil, &SyntaxError{Line: sc.line, Msg: "syntax error (a %if without %endif)"}
	}
	return cmds, nil
}

// AssignCommand is the name of the command a NAME=value statement
// becomes: {"=", NAME, value}. A registry that takes assignments
// registers it; tmux's prompt takes them too (measured).
const AssignCommand = "="

// assignment reads a NAME=value statement: one word, NAME a variable's
// name.
func assignment(argv []string) (name, value string, ok bool) {
	if len(argv) != 1 {
		return "", "", false
	}
	name, value, ok = strings.Cut(argv[0], "=")
	return name, value, ok && isName(name)
}
