package client

import (
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/RESPRiT/trex/internal/command"
	"github.com/RESPRiT/trex/internal/rex"
)

// Config files (#26): trex reads tmux's syntax (command.ParseConfig) and
// runs the commands it has, as tmux runs a config file:
//
//   - A structural error (quotes, braces, an unknown %directive, an
//     unbalanced %if) is reported at its line, and nothing in that file
//     runs, as in tmux.
//   - Anything else is per command: reported as file:N: message, counted,
//     and the file goes on. What tmux would also refuse (an unknown
//     command, a bad flag, a bad option or value, a failed bind) is an
//     error; what only trex can't do is skipped: a tmux command trex
//     doesn't have (run-shell among them: trex runs no shell), if-shell
//     without -F, an option with no effect in trex or a value it
//     refuses, and a command that would change the view or take input
//     (not run from a config file).
//   - Every error and skip goes to the list show-messages shows and to the
//     log (TREX_LOG); after startup or a source-file with errors, the
//     status line says how many.
//
// Startup: cmd/trex reads and parses the files (LoadConfig) before it
// connects; the client runs them before its first frame, over the
// default tables and before the command line's flags (Options.Config).

// maxConfigBytes is the largest config file trex reads.
const maxConfigBytes = 1 << 20

// maxFileMessages is the most messages one file adds to the list: past
// it, one line says how many more there were, so binary junk can't flood.
const maxFileMessages = 50

// maxSourceDepth is how many files may be open at once, a source-file
// nesting them, as in tmux (measured: the 51st is "too many nested
// files", and the 50 before it run).
const maxSourceDepth = 50

// confMsg is one line of the config list.
type confMsg struct {
	text string // file:N: message, or a load's header
	skip bool   // something only trex can't do, not an error
	head bool   // a load's header line
}

// Config is the config files cmd/trex read at startup, parsed, for
// Options.Config: one load, with what reading and parsing reported.
type Config struct {
	load  *confLoad
	files []confFile
}

// confFile is a parsed config file.
type confFile struct {
	path string
	cmds []command.ConfCmd
}

// ConfigPath is a config file to read: Required for one named with -f,
// whose absence is an error; a default file that doesn't exist is
// silently passed over.
type ConfigPath struct {
	Path     string
	Required bool
}

// LoadConfig reads and parses the files in order. A required file that
// doesn't exist is the error it returns; every other problem (not a
// regular file, unreadable, too large, a structural error) is reported in
// the Config, and the files after it are still read.
func LoadConfig(paths []ConfigPath) (*Config, error) {
	cfg := &Config{load: newLoad()}
	for _, p := range paths {
		src, err := readConfigFile(p.Path)
		switch {
		case errors.Is(err, os.ErrNotExist) && p.Required:
			return nil, fmt.Errorf("%s: %w", p.Path, err)
		case errors.Is(err, os.ErrNotExist):
			continue
		}
		cfg.load.names = append(cfg.load.names, p.Path)
		r := cfg.load.report(p.Path)
		if err != nil {
			r.add(0, err.Error(), msgError)
			continue
		}
		cmds, err := parseConfig(src, r)
		if err != nil {
			continue
		}
		cfg.files = append(cfg.files, confFile{path: p.Path, cmds: cmds})
	}
	return cfg, nil
}

// readConfigFile reads a config file. It looks before it opens: only a
// regular file (a symbolic link followed) is opened, and opened without
// blocking, so a FIFO, a device or a socket can't hold the loop. An error
// doesn't name the file (the caller does), but for a missing file, whose
// error is os.ErrNotExist.
func readConfigFile(path string) (string, error) {
	st, err := os.Stat(path)
	if err != nil {
		return "", pathless(err)
	}
	if null, err := os.Stat(os.DevNull); err == nil && os.SameFile(st, null) {
		return "", nil // the null device reads as an empty file (-f /dev/null)
	}
	switch {
	case st.IsDir():
		return "", errors.New("is a directory")
	case !st.Mode().IsRegular():
		return "", errors.New("not a regular file")
	case st.Size() > maxConfigBytes:
		return "", fmt.Errorf("larger than %d bytes", maxConfigBytes)
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", pathless(err)
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
		return "", errors.New("not a regular file") // swapped since the look
	}
	b, err := io.ReadAll(io.LimitReader(f, maxConfigBytes+1))
	if err != nil {
		return "", pathless(err)
	}
	if len(b) > maxConfigBytes {
		return "", fmt.Errorf("larger than %d bytes", maxConfigBytes)
	}
	return string(b), nil
}

// pathless is err without the path an *os.PathError names, keeping
// os.ErrNotExist matchable.
func pathless(err error) error {
	var pe *os.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	return err
}

// parseConfig parses one file's source, with trex's variables and its
// condition evaluator for %if (no pane: only the format's shape, constants,
// the host and the server's host count), reporting to r. Its assignments are commands
// (command.AssignCommand), applied as they run: never for a file with a
// structural error or source-file -n. A structural error is reported at
// its line.
func parseConfig(src string, r *confReport) ([]command.ConfCmd, error) {
	var none *Client
	cmds, err := command.ParseConfig(src, command.ConfOptions{
		Expand: &command.Expand{Var: lookupVar, Home: homeDir, Limit: &r.load.exp},
		Cond: func(format string) (bool, error) {
			if err := checkCondFormat(format); err != nil {
				return false, err
			}
			return none.condTrue(format, "")
		},
		Skip: func(line int, msg string) { r.add(line, msg, msgUnjudged) },
	})
	if err != nil {
		line := 0
		var se *command.SyntaxError
		if errors.As(err, &se) {
			line = se.Line
		}
		r.add(line, err.Error()+": nothing in the file run", msgError)
		return nil, err
	}
	return cmds, nil
}

// activeLoad is the load running, whose budgets every parse and command
// in it draw on (Registry.SetLimit, runRest): nil outside one. Loop only.
var activeLoad *confLoad

// count counts a command the load runs, at any depth (runRest), and is
// the error once the load is past maxLoadCommands, which stops it.
func (l *confLoad) count() error {
	if l.cmds++; l.cmds > maxLoadCommands {
		l.stopped = true
		return errLoadCommands
	}
	return nil
}

// errLoadCommands is the stop when a load runs too many commands.
var errLoadCommands = fmt.Errorf("more than %d commands in one load: the rest not run", maxLoadCommands)

// The limits of one load: the files read at startup, or one source-file
// command from a prompt or a binding, with every file they source.
const (
	maxLoadFiles     = 200      // files read
	maxLoadCommands  = 20000    // commands run
	maxLoadExpansion = 64 << 20 // bytes ~ and $VAR expand to
	maxLoadMessages  = 1000     // lines kept for the list
)

// msgKind is what a config message is.
type msgKind int

const (
	msgError    msgKind = iota // tmux would refuse it too
	msgSkip                    // only trex can't do it
	msgUnjudged                // a %if trex can't judge: no branch ran (a skip)
)

// confLoad is one load: its files' reports in the order they started,
// its counts, its budgets, and the files being sourced (the stack).
type confLoad struct {
	names                 []string // the files it was asked for, for its header
	reports               []*confReport
	stack                 []string
	files, cmds           int
	stopped, stopSaid     bool
	exp                   int // expansion bytes left
	errs, skips, unjudged int
	kept, dropped         int // message lines kept, and past maxLoadMessages
}

func newLoad() *confLoad { return &confLoad{exp: maxLoadExpansion} }

// report starts a file's report.
func (l *confLoad) report(file string) *confReport {
	r := &confReport{load: l, file: file}
	l.reports = append(l.reports, r)
	return r
}

// confReport is one file's messages, at most maxFileMessages of its own,
// so the files it sources can't take its lines.
type confReport struct {
	load    *confLoad
	file    string
	msgs    []confMsg
	dropped int
}

// add reports msg at line (0 for the file as a whole).
func (r *confReport) add(line int, msg string, kind msgKind) {
	l := r.load
	switch kind {
	case msgError:
		l.errs++
	case msgSkip:
		l.skips++
	case msgUnjudged:
		l.skips++
		l.unjudged++
	}
	if len(r.msgs) >= maxFileMessages {
		r.dropped++
		return
	}
	if l.kept >= maxLoadMessages {
		l.dropped++
		return
	}
	l.kept++
	where := displayPath(r.file)
	if line > 0 {
		where = fmt.Sprintf("%s:%d", where, line)
	}
	r.msgs = append(r.msgs, confMsg{text: where + ": " + msg, skip: kind != msgError})
}

// stop ends the load, saying why once.
func (l *confLoad) stop(r *confReport, line int, why string) {
	l.stopped = true
	if !l.stopSaid {
		l.stopSaid = true
		r.add(line, strings.TrimSuffix(why, ": the rest not run")+": the rest not run", msgError)
	}
}

// confRun is a config file running: the Ctx's conf, for commands that
// report (set-option's skips, source-file's nesting).
type confRun struct {
	r    *confReport
	line int // the command running
}

// report reports msg for the command running.
func (run *confRun) report(msg string, skip bool) {
	kind := msgError
	if skip {
		kind = msgSkip
	}
	run.r.add(run.line, msg, kind)
}

// runConfigFile runs a parsed file's commands, each as a list of its own
// with a config source, reporting to r; parseOnly resolves them without
// running (source-file -n). Only commands marked Spec.Config run: another
// is said not to run from a config file, unless its own check already
// says why it can't (send-keys q gives the same message here as in a
// binding). Every command the load runs counts against its budget, at
// any depth (runRest); one not run counts here.
func (c *Client) runConfigFile(r *confReport, cmds []command.ConfCmd, parseOnly bool) {
	outer := activeLoad
	activeLoad = r.load
	defer func() { activeLoad = outer }()
	run := &confRun{r: r}
	for _, cc := range cmds {
		if c.quit != nil || r.load.stopped {
			break
		}
		run.line = cc.Line
		if cc.Err != nil {
			run.report(cc.Err.Error(), false)
			continue
		}
		s, lookErr := commands.Lookup(cc.Argv[0])
		cmd, err := commands.Resolve(cc.Argv)
		if lookErr == nil && !s.Config {
			if err == nil || !onlyTrex(err) {
				err = fmt.Errorf("%s: not run from a config file", s.Name)
			}
			if r.load.count() != nil {
				r.load.stop(r, cc.Line, errLoadCommands.Error())
				break
			}
			run.report(configWording(err), true)
			continue
		}
		if err != nil {
			if r.load.count() != nil {
				r.load.stop(r, cc.Line, errLoadCommands.Error())
				break
			}
			run.report(configWording(err), onlyTrex(err))
			continue
		}
		if parseOnly {
			continue
		}
		x := c.newCtx(SrcFile)
		x.conf = run
		x.onErr = func(err error) { run.report(configWording(err), onlyTrex(err)) }
		if err := c.runList(x, command.List{cmd}); err != nil {
			if errors.Is(err, errLoadCommands) {
				r.load.stop(r, cc.Line, err.Error())
				break
			}
			run.report(configWording(err), onlyTrex(err))
		}
	}
}

// onlyTrex reports whether err is something only trex can't do, which a
// config skips rather than counts as an error: what matches
// command.ErrUnsupported (a tmux command trex lacks, and trex's other
// refusals of what tmux takes), or a flag tmux's command takes and
// trex's doesn't (resize-pane -L).
func onlyTrex(err error) bool {
	var fe *command.FlagError
	return errors.Is(err, command.ErrUnsupported) || errors.As(err, &fe) && command.TmuxHasFlag(fe.Cmd, fe.Flag)
}

// configWording is how a config's list words err: a flag tmux takes and
// trex doesn't as "resize-pane -L: not supported in trex".
func configWording(err error) string {
	var fe *command.FlagError
	if errors.As(err, &fe) && command.TmuxHasFlag(fe.Cmd, fe.Flag) {
		return fmt.Sprintf("%s -%c: %v", fe.Cmd, fe.Flag, command.ErrUnsupported)
	}
	return err.Error()
}

// displayPath is path as the list shows it: under HOME as ~/...
func displayPath(path string) string {
	if home, ok := lookupVar("HOME"); ok && home != "" && home != "/" {
		if rel, ok := strings.CutPrefix(path, strings.TrimSuffix(home, "/")+"/"); ok {
			return "~/" + rel
		}
	}
	return path
}

// finishLoad puts a load in the list, under a header line, logs it, and
// says on the status line what went wrong, if anything.
func (c *Client) finishLoad(l *confLoad) {
	if len(l.reports) == 0 {
		return // nothing read, nothing missing (source-file -q)
	}
	var names []string
	for _, n := range l.names {
		names = append(names, displayPath(n))
	}
	if len(names) == 0 {
		names = append(names, "nothing")
	}
	head := fmt.Sprintf("loaded %s: %d %s, %d skipped", strings.Join(names, ", "), l.errs, plural(l.errs, "error", "errors"), l.skips)
	if l.unjudged > 0 {
		head += fmt.Sprintf(", %d %s not understood", l.unjudged, plural(l.unjudged, "condition", "conditions"))
	}
	msgs := []confMsg{{text: head, head: true}}
	for _, r := range l.reports {
		msgs = append(msgs, r.msgs...)
		if r.dropped > 0 {
			msgs = append(msgs, confMsg{text: fmt.Sprintf("%s: %d more not shown", displayPath(r.file), r.dropped)})
		}
	}
	if l.dropped > 0 {
		msgs = append(msgs, confMsg{text: fmt.Sprintf("%d more not shown", l.dropped)})
	}
	c.addConfigMessages(msgs)
	c.flashConfig(l)
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// addConfigMessages adds lines to the list and the log, each logged
// quoted so a newline in a file's name can't split it.
func (c *Client) addConfigMessages(msgs []confMsg) {
	for _, m := range msgs {
		kind := "error"
		switch {
		case m.head:
			kind = "load"
		case m.skip:
			kind = "skipped"
		}
		log.Printf("config %s: %q", kind, m.text)
	}
	c.confMsgs = append(c.confMsgs, msgs...)
	if over := len(c.confMsgs) - maxConfigMessages; over > 0 {
		c.confMsgs = append([]confMsg(nil), c.confMsgs[over:]...)
	}
}

// maxConfigMessages is the most lines the list keeps: the newest.
const maxConfigMessages = 2000

// flashConfig says on the status line how many errors a load had and how
// many %if conditions it couldn't judge (whose whole block didn't run),
// if any: skips alone say nothing. The message waits for the list that
// ran the load to end, and joins the last message it showed (bind r
// source-file f \; display reloaded: "reloaded; config: 2 errors ...").
func (c *Client) flashConfig(l *confLoad) {
	var parts []string
	if l.errs > 0 {
		parts = append(parts, fmt.Sprintf("%d %s", l.errs, plural(l.errs, "error", "errors")))
	}
	if l.unjudged > 0 {
		parts = append(parts, fmt.Sprintf("%d %s not understood", l.unjudged, plural(l.unjudged, "condition", "conditions")))
	}
	if len(parts) == 0 {
		return
	}
	how := "show-messages"
	if p := c.prefixHelpName(); p != "" {
		how = p + " : show-messages"
	}
	c.confFlash = fmt.Sprintf("config: %s (%s)", strings.Join(parts, ", "), how)
	c.post(func() {
		if c.confFlash != "" {
			c.flash("")
		}
	})
}

// runStartupConfig runs the files cmd/trex read, before the first frame:
// over the default tables, before the flags. A session state stands in
// until the real one is installed, so a command that looks at the view
// finds an empty one.
func (c *Client) runStartupConfig(cfg *Config) {
	if cfg == nil {
		return
	}
	if c.sessionState == nil {
		c.sessionState = newSessionState("", &rex.View{})
		defer func() { c.sessionState = nil }()
	}
	for _, f := range cfg.files {
		var r *confReport
		for _, rr := range cfg.load.reports {
			if rr.file == f.path {
				r = rr
			}
		}
		cfg.load.stack = []string{absPath(f.path)}
		cfg.load.files++
		c.runConfigFile(r, f.cmds, false)
	}
	cfg.load.stack = nil
	c.finishLoad(cfg.load)
}

// absPath is path made absolute and cleaned, for the source stack.
func absPath(path string) string {
	if p, err := filepath.Abs(path); err == nil {
		path = p
	}
	if p, err := filepath.EvalSymlinks(path); err == nil {
		path = p
	}
	return path
}

// sourceFile reads, parses and runs one file in load l (source-file),
// reporting to a report of its own. A file already being sourced is
// refused, and so is one past the load's budget: that stop is reported
// for the sourcing line (from, the file running source-file, if any).
func (c *Client) sourceFile(l *confLoad, path string, parseOnly bool, from *confRun) error {
	if len(l.stack) >= maxSourceDepth {
		return errors.New("too many nested files")
	}
	abs := absPath(path)
	if slices.Contains(l.stack, abs) {
		return fmt.Errorf("%s is already being sourced", displayPath(path))
	}
	if l.files >= maxLoadFiles {
		why := fmt.Sprintf("more than %d files in one load", maxLoadFiles)
		switch {
		case from != nil:
			l.stop(from.r, from.line, why)
		case len(l.reports) > 0:
			l.stop(l.reports[len(l.reports)-1], 0, why)
		}
		l.stopped = true
		return nil
	}
	l.files++
	r := l.report(path)
	src, err := readConfigFile(path)
	if err != nil {
		r.add(0, err.Error(), msgError)
		return nil
	}
	cmds, err := parseConfig(src, r)
	if err != nil {
		return nil
	}
	l.stack = append(l.stack, abs)
	defer func() { l.stack = l.stack[:len(l.stack)-1] }()
	c.runConfigFile(r, cmds, parseOnly)
	return nil
}

// expandConfigPath makes a source-file path absolute: relative to trex's
// working directory, as tmux 3.8 resolves one against the working
// directory, from a config file too (measured: a file sourcing
// only-s.conf found the one in the working directory, not the one beside
// it).
func expandConfigPath(path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	if wd, err := os.Getwd(); err == nil {
		return filepath.Join(wd, path)
	}
	return path
}

// hasGlob reports whether path has a glob character.
func hasGlob(path string) bool { return strings.ContainsAny(path, "*?[") }
