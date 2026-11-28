package command

import (
	"slices"
	"strings"
)

// Binding is a key bound to commands in a key table.
type Binding struct {
	Key  string // the key's canonical name (keys.Name): "C-b", "%", "Up"
	Cmds List
	Note string // a description for help
	// Repeat makes the binding repeatable (bind-key -r): after it runs,
	// the next key comes from the same table for a while (repeat-time).
	Repeat bool
}

// Table is a named key table, such as "root" or "prefix".
type Table struct {
	Name     string
	bindings map[string]*Binding
}

// Bind adds b, replacing any existing binding for b.Key.
func (t *Table) Bind(b Binding) {
	t.bindings[b.Key] = &b
}

// Unbind removes key's binding and reports whether there was one.
func (t *Table) Unbind(key string) bool {
	_, ok := t.bindings[key]
	delete(t.bindings, key)
	return ok
}

// Lookup returns key's binding, or nil.
func (t *Table) Lookup(key string) *Binding {
	return t.bindings[key]
}

// List returns the table's bindings, sorted by key.
func (t *Table) List() []*Binding {
	bs := make([]*Binding, 0, len(t.bindings))
	for _, b := range t.bindings {
		bs = append(bs, b)
	}
	slices.SortFunc(bs, func(a, b *Binding) int { return strings.Compare(a.Key, b.Key) })
	return bs
}

// Tables is a set of key tables by name.
type Tables struct {
	tables map[string]*Table
}

// NewTables returns an empty set of tables.
func NewTables() *Tables {
	return &Tables{tables: map[string]*Table{}}
}

// Table returns the named table, creating it if needed, as tmux's bind-key
// does.
func (ts *Tables) Table(name string) *Table {
	t := ts.tables[name]
	if t == nil {
		t = &Table{Name: name, bindings: map[string]*Binding{}}
		ts.tables[name] = t
	}
	return t
}

// Find returns the named table, or nil if it doesn't exist.
func (ts *Tables) Find(name string) *Table {
	return ts.tables[name]
}

// Names returns the tables' names, sorted.
func (ts *Tables) Names() []string {
	names := make([]string, 0, len(ts.tables))
	for n := range ts.tables {
		names = append(names, n)
	}
	slices.Sort(names)
	return names
}
