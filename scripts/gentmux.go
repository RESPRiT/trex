//go:build ignore

// Command gentmux writes the tables of tmux's command names and options
// that trex's config support checks names against:
//
//	internal/command/tmux_commands.go  tmux's commands, their aliases and
//	                                   usage lines, and the copy-mode
//	                                   commands its manual lists
//	internal/options/tmux_options.go   tmux's options: name, scope, type,
//	                                   default, number bounds, choices,
//	                                   a colour's error and whether it
//	                                   takes ""
//
// Everything is measured from outside a running tmux, never taken from
// its source: list-commands for the commands and their usage; show-options for the
// options, their defaults and whether they are arrays; the error each
// option gives a nonsense value for its type; whether it takes an element
// index (name[0]), for an array; set-option probes for a
// number's bounds; and for a choice option, the words its synopsis in
// the man page offers, each kept only if set-option accepts it, ordered
// with the two set-option toggles between first (found by toggling from
// each value).
//
// tmux runs on a private socket (-L) with -f /dev/null, in a scrubbed
// environment with a scratch HOME, so no user configuration or
// environment leaks into the defaults; the server is killed at the end.
//
// Run from the repository root: go run scripts/gentmux.go
package main

import (
	"bytes"
	"fmt"
	"go/format"
	"log"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

var (
	sock string
	env  []string
)

func tmux(args ...string) (string, error) {
	cmd := exec.Command("tmux", append([]string{"-L", sock, "-f", "/dev/null"}, args...)...)
	cmd.Env = env
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	if err != nil {
		msg := strings.TrimSpace(errb.String() + out.String())
		if strings.Contains(msg, "no server running") || strings.Contains(msg, "error connecting") {
			start()
			return tmux(args...)
		}
		return out.String(), fmt.Errorf("%s", msg)
	}
	return out.String(), nil
}

func start() {
	cmd := exec.Command("tmux", "-L", sock, "-f", "/dev/null", "new-session", "-d")
	cmd.Env = env
	if out, err := cmd.CombinedOutput(); err != nil {
		log.Fatalf("starting tmux: %v: %s", err, out)
	}
}

type option struct {
	name, scope, typ string
	array            bool
	def              []string
	min, max         int64
	choices          []string
	colourMsg        string // a colour's error: "bad colour" or "invalid colour"
	emptyOK          bool   // a colour that takes ""
}

func main() {
	home, err := os.MkdirTemp("", "gentmux")
	if err != nil {
		log.Fatal(err)
	}
	defer os.RemoveAll(home)
	sock = fmt.Sprintf("trex-gen-%d", os.Getpid())
	env = []string{"HOME=" + home, "PATH=/usr/bin:/bin:/usr/local/bin:/opt/homebrew/bin", "TERM=xterm-256color", "SHELL=/bin/sh", "LANG=C.UTF-8"}
	start()
	defer exec.Command("tmux", "-L", sock, "kill-server").Run()

	vout, err := exec.Command("tmux", "-V").Output()
	if err != nil {
		log.Fatal(err)
	}
	version := strings.TrimSpace(string(vout))

	cmds := commands()
	opts := options()
	page := manPage()
	man := manSynopses(page)
	for _, o := range opts {
		probe(o, man)
	}
	writeGo("internal/command/tmux_commands.go", commandsFile(version, cmds, copyModeCommands(page)))
	writeGo("internal/options/tmux_options.go", optionsFile(version, opts))
}

func commands() [][3]string {
	out, err := tmux("list-commands", "-F", "#{command_list_name}|#{command_list_alias}|#{command_list_usage}")
	if err != nil {
		log.Fatal(err)
	}
	var cmds [][3]string
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		f := strings.SplitN(l, "|", 3)
		if len(f) != 3 {
			log.Fatalf("list-commands: %q", l)
		}
		cmds = append(cmds, [3]string{f[0], f[1], f[2]})
	}
	return cmds
}

var indexed = regexp.MustCompile(`^([^\[ ]+)\[\d+\]$`)

func options() []*option {
	var opts []*option
	byName := map[string]*option{}
	for _, sc := range []struct{ flag, scope string }{{"-s", "Server"}, {"-g", "Session"}, {"-gw", "Window"}} {
		out, err := tmux("show-options", sc.flag)
		if err != nil {
			log.Fatal(err)
		}
		for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
			name, _, _ := strings.Cut(l, " ")
			array := false
			if m := indexed.FindStringSubmatch(name); m != nil {
				name, array = m[1], true
			}
			if byName[name] != nil {
				continue
			}
			o := &option{name: name, scope: sc.scope, array: array}
			byName[name] = o
			opts = append(opts, o)
			v, err := tmux("show-options", "-v", sc.flag, name)
			if err != nil {
				log.Fatal(err)
			}
			v = strings.TrimSuffix(v, "\n")
			if array {
				if v != "" {
					o.def = strings.Split(v, "\n")
				}
			} else {
				o.def = []string{v}
			}
		}
	}
	slices.SortFunc(opts, func(a, b *option) int { return strings.Compare(a.name, b.name) })
	return opts
}

func scopeFlag(o *option) string {
	return map[string]string{"Server": "-s", "Session": "-g", "Window": "-gw"}[o.scope]
}

func accepts(o *option, v string) bool {
	_, err := tmux("set-option", scopeFlag(o), o.name, v)
	return err == nil
}

// probe finds o's type from its error for a nonsense value, and a
// number's bounds or a choice's words.
func probe(o *option, man map[string][]string) {
	// An array shows its elements as name[N], unless it is empty: then
	// only setting element 0 tells it from a string (with a value its
	// elements take: text, a colour, a style).
	for _, v := range []string{"__probe__", "red", "bg=red"} {
		if o.array {
			break
		}
		if _, err := tmux("set-option", scopeFlag(o), o.name+"[0]", v); err == nil {
			o.array, o.def = true, nil
			tmux("set-option", "-u", scopeFlag(o), o.name)
		}
	}
	_, err := tmux("set-option", scopeFlag(o), o.name, "__nonsense__")
	msg := ""
	if err != nil {
		msg = err.Error()
	}
	switch {
	case msg == "":
		o.typ = "String"
	case strings.HasPrefix(msg, "bad value:"):
		o.typ = "Flag"
	case strings.HasPrefix(msg, "value is invalid:"):
		o.typ = "Number"
	case strings.HasPrefix(msg, "unknown value:"):
		o.typ = "Choice"
	case strings.HasPrefix(msg, "bad key:"):
		o.typ = "Key"
	case strings.Contains(msg, "colour:"):
		o.typ = "Colour"
		o.colourMsg, _, _ = strings.Cut(msg, ":")
		el := o.name
		if o.array {
			el += "[0]"
		}
		_, err := tmux("set-option", scopeFlag(o), el, "")
		o.emptyOK = err == nil
	case strings.HasPrefix(msg, "invalid style:"):
		o.typ = "Style"
	default:
		// A string option that checks its value some other way
		// (default-shell, a command): trex takes any value.
		o.typ = "String"
	}
	switch o.typ {
	case "Number":
		if _, err := strconv.ParseInt(o.def[0], 10, 64); err != nil {
			// Checked, but not a plain number (default-size's 80x24):
			// trex takes any value.
			o.typ = "String"
			break
		}
		o.min = bound(o, -1<<31)
		o.max = bound(o, 1<<31-1)
	case "Choice":
		for _, w := range man[o.name] {
			if accepts(o, w) {
				o.choices = append(o.choices, w)
			}
		}
		if len(o.choices) == 0 {
			// The man page names no words for it (cursor-style's
			// list is elsewhere): trex takes any value.
			log.Printf("%s: no choices found; taken as a string", o.name)
			o.typ = "String"
			break
		}
		if o.name == "destroy-unattached" {
			// Not measurable: setting it on destroys the detached session
			// the probe runs in. The man page's order stands (off and on
			// toggle, as tmux's first two values).
			break
		}
		o.choices = togglePairFirst(o)
	}
	// Put the default back, so later probes see tmux as it starts.
	if !o.array && o.typ != "String" {
		tmux("set-option", scopeFlag(o), o.name, o.def[0])
	}
}

// togglePairFirst orders o's choices so the two that set-option with
// no value toggles between come first, as Values.Set takes them: tmux
// toggles between its own first two values and leaves the others (its
// order isn't the man page's: set-clipboard's on stays). Each value is
// set, toggled, and read back; a value that changes is in the pair.
func togglePairFirst(o *option) []string {
	var pair, rest []string
	for _, w := range o.choices {
		tmux("set-option", scopeFlag(o), o.name, w)
		tmux("set-option", scopeFlag(o), o.name)
		got, _ := tmux("show-options", "-v", scopeFlag(o), o.name)
		if strings.TrimSpace(got) != w {
			pair = append(pair, w)
		} else {
			rest = append(rest, w)
		}
	}
	if len(pair) != 2 {
		log.Fatalf("%s: toggling changes %q, not two values", o.name, pair)
	}
	return append(pair, rest...)
}

// bound finds o's least or greatest accepted value, searching
// between its default, accepted, and limit.
func bound(o *option, limit int64) int64 {
	if accepts(o, strconv.FormatInt(limit, 10)) {
		return limit
	}
	good, err := strconv.ParseInt(o.def[0], 10, 64)
	if err != nil || !accepts(o, o.def[0]) {
		log.Fatalf("%s: default %q isn't a number", o.name, o.def[0])
	}
	bad := limit
	for good-bad > 1 || bad-good > 1 {
		mid := good + (bad-good)/2
		if accepts(o, strconv.FormatInt(mid, 10)) {
			good = mid
		} else {
			bad = mid
		}
	}

	return good
}

var synopsis = regexp.MustCompile(`^\s+([a-z0-9-]+) \[([^\]]+)\]\s*$`)

// manPage is tmux's manual as text.
func manPage() string {
	cmd := exec.Command("man", "tmux")
	cmd.Env = append(env, "MANWIDTH=200", "MANPAGER=cat", "PAGER=cat")
	out, err := cmd.Output()
	if err != nil {
		log.Fatalf("man tmux: %v", err)
	}
	return string(regexp.MustCompile(".\b").ReplaceAll(out, nil))
}

var copyModeEntry = regexp.MustCompile(`^     ([a-z][a-z0-9-]+)( |$)`)

// copyModeCommands are the copy-mode commands the manual lists, from "The
// following commands are supported in copy mode:" to the next paragraph.
// tmux's send-keys -X says nothing for a name it doesn't know, so they
// can't be checked against it.
func copyModeCommands(man string) []string {
	var names []string
	in := false
	for _, l := range strings.Split(man, "\n") {
		switch {
		case strings.Contains(l, "The following commands are supported in copy mode:"):
			in = true
		case in && strings.HasPrefix(l, "     ") && len(l) > 5 && l[5] >= 'A' && l[5] <= 'Z':
			in = false
		case in:
			if m := copyModeEntry.FindStringSubmatch(l); m != nil && !slices.Contains(names, m[1]) {
				names = append(names, m[1])
			}
		}
	}
	if len(names) < 50 {
		log.Fatalf("only %d copy-mode commands in the manual", len(names))
	}
	slices.Sort(names)
	return names
}

func manSynopses(clean string) map[string][]string {
	m := map[string][]string{}
	for _, l := range strings.Split(clean, "\n") {
		if s := synopsis.FindStringSubmatch(l); s != nil {
			for _, w := range strings.Split(s[2], "|") {
				m[s[1]] = append(m[s[1]], strings.TrimSpace(w))
			}
		}
	}
	return m
}

func writeGo(path string, src []byte) {
	b, err := format.Source(src)
	if err != nil {
		log.Fatalf("%s: %v\n%s", path, err, src)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		log.Fatal(err)
	}
}

func header(version string) string {
	return "// Code generated by scripts/gentmux.go from " + version + "; DO NOT EDIT.\n" +
		"//\n// Data measured from a running tmux (see scripts/gentmux.go), not\n// taken from tmux's source.\n\n"
}

func commandsFile(version string, cmds [][3]string, copyMode []string) []byte {
	var b strings.Builder
	b.WriteString(header(version))
	b.WriteString("package command\n\n")
	b.WriteString("// TmuxVersion is the tmux whose command names tmuxCommands lists.\n")
	fmt.Fprintf(&b, "const TmuxVersion = %q\n\n", version)
	b.WriteString("// tmuxCommands are tmux's commands, each with its alias or \"\" and its\n")
	b.WriteString("// usage as list-commands prints it.\n")
	b.WriteString("var tmuxCommands = [][3]string{\n")
	for _, c := range cmds {
		fmt.Fprintf(&b, "\t{%q, %q, %q},\n", c[0], c[1], c[2])
	}
	b.WriteString("}\n")
	b.WriteString("\n// tmuxCopyModeCommands are the copy-mode commands tmux's manual lists.\n")
	b.WriteString("var tmuxCopyModeCommands = map[string]bool{\n")
	for _, c := range copyMode {
		fmt.Fprintf(&b, "\t%q: true,\n", c)
	}
	b.WriteString("}\n")
	return []byte(b.String())
}

func optionsFile(version string, opts []*option) []byte {
	var b strings.Builder
	b.WriteString(header(version))
	b.WriteString("package options\n\n")
	b.WriteString("// TmuxVersion is the tmux whose options tmuxOptions lists.\n")
	fmt.Fprintf(&b, "const TmuxVersion = %q\n\n", version)
	b.WriteString("// tmuxOptions are tmux's options with tmux's defaults.\n")
	b.WriteString("var tmuxOptions = []Def{\n")
	for _, o := range opts {
		fmt.Fprintf(&b, "\t{Name: %q, Scope: %s, Type: %s", o.name, o.scope, o.typ)
		if o.array {
			b.WriteString(", Array: true")
			if len(o.def) > 0 {
				fmt.Fprintf(&b, ", Defaults: %#v", o.def)
			}
		} else {
			fmt.Fprintf(&b, ", Default: %q", o.def[0])
		}
		if o.typ == "Number" {
			fmt.Fprintf(&b, ", Min: %d, Max: %d", o.min, o.max)
		}
		if len(o.choices) > 0 {
			fmt.Fprintf(&b, ", Choices: %#v", o.choices)
		}
		if o.typ == "Colour" {
			fmt.Fprintf(&b, ", ColourMsg: %q, EmptyOK: %v", o.colourMsg, o.emptyOK)
		}
		b.WriteString("},\n")
	}
	b.WriteString("}\n")
	return []byte(b.String())
}
