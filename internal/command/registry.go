package command

import (
	"fmt"
	"slices"
	"strings"
)

// Handler runs a command against the client C.
type Handler[C any] func(C, *Args) error

// Command is a resolved command with parsed arguments, ready to run.
type Command struct {
	Spec *Spec
	Args *Args
	Argv []string // as written, for help and errors
}

// List is a sequence of commands, such as one key binding or prompt line.
type List []Command

// String renders the list back in command syntax.
func (l List) String() string {
	var b strings.Builder
	for i, c := range l {
		if i > 0 {
			b.WriteString(" ; ")
		}
		for j, w := range c.Argv {
			if j > 0 {
				b.WriteByte(' ')
			}
			b.WriteString(quote(w))
		}
	}
	return b.String()
}

type entry[C any] struct {
	spec    *Spec
	handler Handler[C]
}

// Registry maps command names to specs and handlers.
type Registry[C any] struct {
	byName  map[string]*entry[C]
	byAlias map[string]*entry[C]
	tmux    bool        // UseTmuxNames
	expand  *Expand     // SetExpand
	conf    ConfOptions // SetConfig: %if
	limit   func() *int // SetLimit
}

// SetLimit makes every Parse expand within the budget limit returns (an
// Expand.Limit), asked afresh for each parse; with none set, a parse may
// expand defaultParseLimit bytes.
func (r *Registry[C]) SetLimit(limit func() *int) { r.limit = limit }

// defaultParseLimit is what one Parse may expand with no SetLimit.
const defaultParseLimit = 1 << 20

// SetConfig gives Parse what ParseConfig needs beyond the expansion: a
// command line, a binding's command string or a { } block's source is
// parsed as a config file, as tmux parses one (%if, NAME=value, which is
// the command AssignCommand).
func (r *Registry[C]) SetConfig(o ConfOptions) { r.conf = o }

// SetExpand makes Parse expand as SplitExpand does with e (nil: not at
// all), as tmux expands ~ and $VAR in whatever it parses: a prompt line,
// a key binding's command string, if-shell's commands.
func (r *Registry[C]) SetExpand(e *Expand) { r.expand = e }

// NewRegistry returns an empty registry.
func NewRegistry[C any]() *Registry[C] {
	return &Registry[C]{byName: map[string]*entry[C]{}, byAlias: map[string]*entry[C]{}}
}

// Register adds a command. It panics on a bad spec or a duplicate name or
// alias: commands are registered at init, so these are programming errors.
func (r *Registry[C]) Register(s Spec, h Handler[C]) {
	if err := s.validate(); err != nil {
		panic(err)
	}
	for _, n := range []string{s.Name, s.Alias} {
		if n == "" {
			continue
		}
		if r.byName[n] != nil || r.byAlias[n] != nil {
			panic(fmt.Sprintf("command %s registered twice", n))
		}
	}
	e := &entry[C]{spec: &s, handler: h}
	r.byName[s.Name] = e
	if s.Alias != "" {
		r.byAlias[s.Alias] = e
	}
}

// Lookup finds a command by exact name, alias, or unambiguous prefix of a
// name, as tmux does. With UseTmuxNames, names and prefixes are judged
// against tmux's commands too.
func (r *Registry[C]) Lookup(name string) (*Spec, error) {
	e, err := r.lookup(name)
	if err != nil {
		return nil, err
	}
	return e.spec, nil
}

func (r *Registry[C]) lookup(name string) (*entry[C], error) {
	if e := r.byName[name]; e != nil {
		return e, nil
	}
	if e := r.byAlias[name]; e != nil {
		return e, nil
	}
	if r.tmux {
		return r.lookupTmux(name)
	}
	var found []*entry[C]
	if name != "" {
		for n, e := range r.byName {
			if strings.HasPrefix(n, name) {
				found = append(found, e)
			}
		}
	}
	switch len(found) {
	case 0:
		return nil, fmt.Errorf("unknown command: %s", name)
	case 1:
		return found[0], nil
	}
	names := make([]string, len(found))
	for i, e := range found {
		names[i] = e.spec.Name
	}
	slices.Sort(names)
	return nil, fmt.Errorf("ambiguous command: %s, could be: %s", name, strings.Join(names, ", "))
}

// Specs returns every command, sorted by name.
func (r *Registry[C]) Specs() []*Spec {
	specs := make([]*Spec, 0, len(r.byName))
	for _, e := range r.byName {
		specs = append(specs, e.spec)
	}
	slices.SortFunc(specs, func(a, b *Spec) int { return strings.Compare(a.Name, b.Name) })
	return specs
}

// Resolve looks up argv[0], parses the rest against its spec, and checks
// the arguments with the spec's Check, if any.
func (r *Registry[C]) Resolve(argv []string) (Command, error) {
	if len(argv) == 0 {
		return Command{}, fmt.Errorf("empty command")
	}
	e, err := r.lookup(argv[0])
	if err != nil {
		return Command{}, err
	}
	a, err := e.spec.Parse(argv[1:])
	if err != nil {
		return Command{}, err
	}
	if e.spec.Check != nil {
		if err := e.spec.Check(a); err != nil {
			return Command{}, err
		}
	}
	return Command{Spec: e.spec, Args: a, Argv: argv}, nil
}

// Parse parses src as a config file (ParseConfig, with SetExpand's
// expansion and SetConfig's hooks: %if, NAME=value) and resolves each
// command.
func (r *Registry[C]) Parse(src string) (List, error) {
	o := r.conf
	if r.expand != nil {
		e := *r.expand
		if r.limit != nil {
			e.Limit = r.limit()
		} else {
			n := defaultParseLimit
			e.Limit = &n
		}
		o.Expand = &e
	}
	cmds, err := ParseConfig(src, o)
	if err != nil {
		return nil, err
	}
	l := make(List, 0, len(cmds))
	for _, cc := range cmds {
		if cc.Err != nil {
			return nil, cc.Err
		}
		c, err := r.Resolve(cc.Argv)
		if err != nil {
			return nil, err
		}
		l = append(l, c)
	}
	return l, nil
}

// Exec runs one command, after the spec's Check, if any. It must have
// been resolved by this registry.
func (r *Registry[C]) Exec(c C, cmd Command) error {
	if cmd.Spec == nil {
		return fmt.Errorf("unresolved command: %s", List{cmd})
	}
	e := r.byName[cmd.Spec.Name]
	if e == nil || e.spec != cmd.Spec {
		return fmt.Errorf("unknown command: %s", cmd.Spec.Name)
	}
	a := cmd.Args
	if a == nil {
		a = &Args{}
	}
	if e.spec.Check != nil {
		if err := e.spec.Check(a); err != nil {
			return err
		}
	}
	return e.handler(c, a)
}
