package client

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/RESPRiT/trex/internal/command"
	"github.com/RESPRiT/trex/internal/options"
)

func init() {
	commands.Register(command.Spec{Name: "source-file", Alias: "source", Flags: "Fnqvt:", MinArgs: 1, MaxArgs: -1,
		Usage: "[-Fnqv] [-t target-pane] path ...", Config: true}, cmdSourceFile)
	commands.Register(command.Spec{Name: "show-messages", Alias: "showmsgs", Flags: "JTt:", TakesInput: true,
		Usage: "[-JT] [-t target-client]"}, cmdShowMessages)
	commands.Register(command.Spec{Name: "show-options", Alias: "show", Flags: "AgHpqst:vw", MaxArgs: 1, TakesInput: true,
		Usage: "[-AgHpqsvw] [-t target-pane] [option]"}, cmdShowOptions)
	commands.Register(command.Spec{Name: "show-window-options", Alias: "showw", Flags: "gvt:", MaxArgs: 1, TakesInput: true,
		Usage: "[-gv] [-t target-window] [option]"}, cmdShowWindowOptions)
}

// cmdSourceFile is tmux's source-file: it reads, parses and runs each
// file, as tmux 3.8 does (measured): a relative path is relative to the
// working directory, from a file too; a path may be a glob; a missing
// file (or a glob matching none) is "No such file or directory: PATH",
// unless -q, and the other paths are still read; -n parses without
// running; files nest at most maxSourceDepth deep ("too many nested
// files"). -v is accepted and changes nothing. An empty path is refused
// (tmux reads the working directory, a directory). -F (formats in the
// path) is refused as something only trex can't do.
//
// From a prompt or a binding, one source-file is a load: it and every
// file it sources share the load's budgets, and the list gets one
// header for it; a file already being sourced is refused. The files'
// commands run with a config source: only those marked Spec.Config run.
func cmdSourceFile(x *Ctx, a *command.Args) error {
	c := x.c
	var l *confLoad
	if x.conf != nil {
		l = x.conf.r.load
	} else {
		l = newLoad()
		l.names = a.Positional
	}
	var missing []string
	var failed error
	for _, p := range a.Positional {
		switch {
		case p == "":
			failed = errors.New("source-file: empty path")
			continue
		case a.Has('F'):
			failed = fmt.Errorf("source-file -F: %w", command.ErrUnsupported)
			continue
		}
		path := expandConfigPath(p)
		paths := []string{path}
		if hasGlob(path) {
			paths, _ = filepath.Glob(path)
		}
		if len(paths) == 0 || !hasGlob(path) && !exists(path) {
			if !a.Has('q') {
				missing = append(missing, p)
				if x.conf == nil {
					l.report(path).add(0, "No such file or directory", msgError)
				}
			}
			continue
		}
		for _, f := range paths {
			if l.stopped {
				break
			}
			if err := c.sourceFile(l, f, a.Has('n'), x.conf); err != nil {
				failed = err
			}
		}
	}
	if x.conf == nil {
		c.finishLoad(l)
	}
	if len(missing) > 0 {
		return fmt.Errorf("No such file or directory: %s", strings.Join(missing, ", "))
	}
	return failed
}

// exists reports whether path is there to try: anything but a missing
// file (a symbolic link loop is there, and fails when read).
func exists(path string) bool {
	_, err := os.Stat(path)
	return !errors.Is(err, os.ErrNotExist)
}

// cmdShowMessages opens the config list (the errors and skips of the
// config files run, and of source-file) in help's viewer, newest last.
// tmux's show-messages shows its message log; trex's messages are in
// TREX_LOG.
func cmdShowMessages(x *Ctx, _ *command.Args) error {
	c := x.c
	c.openViewer("config messages", func(c *Client) []helpLine {
		var ls []helpLine
		for _, m := range c.confMsgs {
			kind := "error"
			switch {
			case m.head:
				ls = append(ls, helpLine{heading: true, text: m.text})
				continue
			case m.skip:
				kind = "skipped"
			}
			ls = append(ls, helpLine{key: kind, text: m.text})
		}
		if len(ls) == 0 {
			ls = append(ls, helpLine{text: "no config messages"})
		}
		return ls
	})
	return nil
}

// cmdShowWindowOptions is show-options -w.
func cmdShowWindowOptions(x *Ctx, a *command.Args) error {
	return showOptions(x, a, options.Window)
}

func cmdShowOptions(x *Ctx, a *command.Args) error {
	scope := options.Session
	switch {
	case a.Has('s'):
		scope = options.Server
	case a.Has('w') || a.Has('p'):
		scope = options.Window
	}
	return showOptions(x, a, scope)
}

// showOptions is show-options, in help's viewer, printing what tmux 3.8
// prints (measured): name value per line, the value quoted as tmux quotes
// it (showValue), an array as name[N] value per element, -v the values
// alone. trex keeps one value per option, so the scopes are the options'
// own (-s server, -w or -p window and pane, else session, with the user
// options): with -g every option of the scope, at its default or not;
// without, only those set. A named option (an unambiguous prefix too, or
// name[N]) is shown whatever the scope; an unknown one is tmux's
// "invalid option", and so is an unset user option, unless -q.
func showOptions(x *Ctx, a *command.Args, scope options.Scope) error {
	c := x.c
	values := a.Has('v')
	var lines []helpLine
	add := func(name, value string) {
		if values {
			for _, l := range strings.Split(value, "\n") {
				lines = append(lines, helpLine{text: l})
			}
			return
		}
		lines = append(lines, helpLine{key: name, text: showValue(value)})
	}
	addDef := func(d *options.Def) {
		if d.Array {
			for _, e := range c.opt.Elems(d.Name) {
				add(fmt.Sprintf("%s[%d]", d.Name, e.Index), e.Value)
			}
			return
		}
		add(d.Name, c.opt.String(d.Name))
	}
	if len(a.Positional) == 1 {
		name := a.Positional[0]
		base, index, hasIndex := strings.Cut(name, "[")
		d, err := options.Lookup(base)
		if err == nil && d.Class == options.User && !c.opt.IsSet(d.Name) {
			err = fmt.Errorf("invalid option: %s", name)
		}
		if err != nil {
			if a.Has('q') {
				return nil
			}
			return err
		}
		switch {
		case hasIndex && d.Array:
			idx := strings.TrimSuffix(index, "]")
			for _, e := range c.opt.Elems(d.Name) {
				if fmt.Sprint(e.Index) == idx {
					add(fmt.Sprintf("%s[%s]", d.Name, idx), e.Value)
				}
			}
		case d.Class == options.User:
			add(d.Name, c.opt.String(d.Name))
		default:
			addDef(d)
		}
	} else {
		if scope == options.Session {
			for _, n := range c.opt.UserNames() {
				add(n, c.opt.String(n))
			}
		}
		for _, d := range options.Defs() {
			if d.Scope == scope && (a.Has('g') || c.opt.IsSet(d.Name)) {
				addDef(d)
			}
		}
	}
	if len(lines) == 0 {
		lines = append(lines, helpLine{text: "no options set (show-options -g shows them all)"})
	}
	c.openViewer("options", func(*Client) []helpLine { return lines })
	return nil
}

// showValue quotes an option's value as tmux 3.8's show-options does
// (measured): two single quotes for nothing; a lone special character
// (; $ ~ # quotes braces) after a backslash; otherwise in double quotes
// if it has a blank, a quote, #, ;, $, { or }, its " and $ escaped; a
// backslash doubled, a newline, return and tab as \n \r \t, any other
// control character as \ooo; a leading ~ escaped.
func showValue(s string) string {
	const special = " \"'#;${}"
	switch {
	case s == "":
		return "''"
	case len(s) == 1 && strings.ContainsAny(s, special+"~"):
		return `\` + s
	}
	var b strings.Builder
	quoted := strings.ContainsAny(s, special)
	if quoted {
		b.WriteByte('"')
	}
	for i := 0; i < len(s); i++ {
		switch ch := s[i]; {
		case ch == '\\':
			b.WriteString(`\\`)
		case ch == '\n':
			b.WriteString(`\n`)
		case ch == '\r':
			b.WriteString(`\r`)
		case ch == '\t':
			b.WriteString(`\t`)
		case ch < 0x20 || ch == 0x7f:
			fmt.Fprintf(&b, "\\%03o", ch)
		case quoted && (ch == '"' || ch == '$'):
			b.WriteByte('\\')
			b.WriteByte(ch)
		case ch == '~' && i == 0:
			b.WriteString(`\~`)
		default:
			b.WriteByte(ch)
		}
	}
	if quoted {
		b.WriteByte('"')
	}
	return b.String()
}

// reportSkip reports, for a command run from a config file, something
// only trex can't do; elsewhere it only logs.
func (x *Ctx) reportSkip(msg string) {
	if x.conf != nil {
		x.conf.report(msg, true)
		return
	}
	log.Print(msg)
}
