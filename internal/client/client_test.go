package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"testing"

	uv "github.com/charmbracelet/ultraviolet"

	"github.com/RESPRiT/trex/internal/command"
	"github.com/RESPRiT/trex/internal/keys"
	"github.com/RESPRiT/trex/internal/render"
	"github.com/RESPRiT/trex/internal/rex"
)

type call struct {
	Method  string
	Payload string // JSON, as Rex receives it
}

// recorder stands in for *rex.Conn: it records Go calls and answers Call
// from canned replies.
type recorder struct {
	mu       sync.Mutex
	calls    []call
	requests []call
	replies  map[string]string // method -> JSON result
	errs     map[string]error
}

func (r *recorder) Go(method string, payload any) {
	b, err := json.Marshal(payload)
	if err != nil {
		panic(err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, call{method, string(b)})
}

func (r *recorder) Call(_ context.Context, method string, payload, out any) error {
	b, _ := json.Marshal(payload)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.requests = append(r.requests, call{method, string(b)})
	if err := r.errs[method]; err != nil {
		return err
	}
	reply, ok := r.replies[method]
	if !ok {
		return errors.New("no reply for " + method)
	}
	return json.Unmarshal([]byte(reply), out)
}

// fakeScreen records frames and invalidations.
type fakeScreen struct {
	frames      []*render.Frame
	invalidated int
}

func (s *fakeScreen) Draw(f *render.Frame) error { s.frames = append(s.frames, f); return nil }
func (s *fakeScreen) Invalidate()                { s.invalidated++ }

// testView has window w0 split into b0 | b2, and w1 with b1 zoomed. All
// blocks are owned by "me", the test client.
func testView() *rex.View {
	return &rex.View{
		Revision:       1,
		Label:          "work",
		ActiveWindowID: "w0",
		Windows: []rex.Window{
			{WindowID: "w0", Label: "one", FocusedBlockID: "b0", Layers: []rex.Layer{{
				Kind: "tiled",
				Layout: &rex.Node{Split: &rex.Split{Direction: "horizontal", Ratio: 0.5,
					Before: rex.Node{BlockID: "b0"}, After: rex.Node{BlockID: "b2"}}},
				Blocks: []rex.Block{{BlockID: "b0", Owner: "me"}, {BlockID: "b2", Owner: "me"}},
			}}},
			{WindowID: "w1", FocusedBlockID: "b1", TiledZoomedBlockID: "b1", Layers: []rex.Layer{{
				Kind:   "tiled",
				Layout: &rex.Node{BlockID: "b1"},
				Blocks: []rex.Block{{BlockID: "b1", Label: "zsh", Owner: "me"}},
			}}},
		},
	}
}

// testClient returns a client attached to testView with no connection or
// terminal. Every block has a paneState already, so applyView never opens
// a stream, and the initial applyView's claims and resizes are cleared.
func testClient(t *testing.T, prefix string) (*Client, *recorder) {
	t.Helper()
	c, err := newClient(Options{Prefix: prefix})
	if err != nil {
		t.Fatal(err)
	}
	rec := &recorder{replies: map[string]string{}, errs: map[string]error{}}
	c.setCaller(nil, rec, "me")
	c.setSession(newSessionState("sess", testView()))
	for _, b := range []string{"b0", "b1", "b2"} {
		c.panes[b] = &paneState{}
	}
	c.r = &fakeScreen{}
	c.w, c.h = 40, 10
	c.applyView()
	rec.calls = nil
	return c, rec
}

// pump runs everything posted to the loop so far.
func pump(c *Client) {
	for {
		select {
		case <-c.wake:
			c.runPosted()
		default:
			return
		}
	}
}

func key(name string) uv.Key {
	k, err := keys.Parse(name)
	if err != nil {
		panic(err)
	}
	return k
}

func press(c *Client, names ...string) {
	for _, n := range names {
		c.handleInput(uv.KeyPressEvent(key(n)))
	}
}

func keyJSON(t *testing.T, name string) string {
	t.Helper()
	ev, ok := keys.Translate(key(name), "press")
	if !ok {
		t.Fatalf("can't translate %s", name)
	}
	b, _ := json.Marshal(map[string]any{"session_id": "sess", "key": ev})
	return string(b)
}

func checkCalls(t *testing.T, what string, got []call, want ...call) {
	t.Helper()
	if len(got) != len(want) {
		t.Errorf("%s: calls = %v, want %v", what, got, want)
		return
	}
	for i := range got {
		if got[i] != want[i] {
			t.Errorf("%s: call %d = %v, want %v", what, i, got[i], want[i])
		}
	}
}

const shellJSON = `{"block":{"flavor":"com.superlogical.terminal.shell"}}`

// TestPrefixCommands drives every default binding through the key path and
// checks the Rex calls against what the pre-registry client sent.
func TestPrefixCommands(t *testing.T) {
	tests := []struct {
		key    string
		active string // active window ID
		want   []call
	}{
		{"c", "w0", []call{{"session.new_window", `{"layout":` + shellJSON + `,"session_id":"sess"}`}}},
		{"n", "w0", []call{{"session.focus_next_window", `{"session_id":"sess"}`}}},
		{"p", "w0", []call{{"session.focus_previous_window", `{"session_id":"sess"}`}}},
		{"o", "w0", []call{{"session.focus_next_pane", `{"session_id":"sess"}`}}},
		{"%", "w0", []call{{"session.new_split", `{"anchor_id":"b0","direction":"horizontal","focus":true,"layout":` + shellJSON + `,"session_id":"sess","side":"after"}`}}},
		{`"`, "w0", []call{{"session.new_split", `{"anchor_id":"b0","direction":"vertical","focus":true,"layout":` + shellJSON + `,"session_id":"sess","side":"after"}`}}},
		{"%", "", nil},
		{`"`, "", nil},
		{"up", "w0", []call{{"session.focus_direction", `{"direction":"up","session_id":"sess","wrap":true}`}}},
		{"down", "w0", []call{{"session.focus_direction", `{"direction":"down","session_id":"sess","wrap":true}`}}},
		{"left", "w0", []call{{"session.focus_direction", `{"direction":"left","session_id":"sess","wrap":true}`}}},
		{"right", "", []call{{"session.focus_direction", `{"direction":"right","session_id":"sess","wrap":true}`}}},
		{"z", "w0", []call{{"session.zoom_block", `{"block_id":"b0","session_id":"sess","zoom":true}`}}},
		{"z", "w1", []call{{"session.zoom_block", `{"block_id":"b1","session_id":"sess","zoom":false}`}}},
		{"z", "", nil},
		{"x", "w1", []call{{"block.close", `{"block_id":"b1","session_id":"sess","undoable":true}`}}},
		{"x", "", nil},
		{"0", "w1", []call{{"session.focus_window", `{"session_id":"sess","window_id":"w0"}`}}},
		{"1", "w0", []call{{"session.focus_window", `{"session_id":"sess","window_id":"w1"}`}}},
		{"2", "w0", nil},
		{"9", "w0", nil},
		{"r", "w0", nil},
	}
	for _, tt := range tests {
		c, rec := testClient(t, "ctrl+b")
		c.view.ActiveWindowID = tt.active
		press(c, "ctrl+b")
		if c.table != "prefix" || !c.dirty || len(rec.calls) != 0 {
			t.Fatalf("after prefix: table %q, dirty %v, calls %v", c.table, c.dirty, rec.calls)
		}
		c.dirty = false
		press(c, tt.key)
		checkCalls(t, "prefix "+tt.key+" in "+tt.active, rec.calls, tt.want...)
		if c.table != "root" || !c.dirty || c.message != "" || c.quit != nil {
			t.Errorf("prefix %s: table %q, dirty %v, message %q, quit %v", tt.key, c.table, c.dirty, c.message, c.quit)
		}
	}
}

func TestDetach(t *testing.T) {
	c, rec := testClient(t, "ctrl+b")
	press(c, "ctrl+b", "d")
	if c.quit != errDetached || len(rec.calls) != 0 {
		t.Errorf("quit %v, calls %v", c.quit, rec.calls)
	}

	// EOF on stdin detaches.
	c, _ = testClient(t, "ctrl+b")
	c.handleInput(uv.KeyPressEvent{Code: -1})
	if c.quit != errDetached {
		t.Errorf("EOF: quit %v", c.quit)
	}
}

func TestUnknownPrefixKey(t *testing.T) {
	// The message keeps uv's spelling of the key, as before.
	for k, msg := range map[string]string{"q": "unknown command: q", "F5": "unknown command: f5", "M-x": "unknown command: alt+x"} {
		c, rec := testClient(t, "ctrl+b")
		press(c, "ctrl+b", k)
		if c.message != msg || len(rec.calls) != 0 || c.table != "root" {
			t.Errorf("%s: message %q, calls %v, table %q", k, c.message, rec.calls, c.table)
		}
	}
}

func TestBadPrefix(t *testing.T) {
	err := Attach(nil, "s", nil, nil, Options{Prefix: "ctrl+nope"})
	if err == nil || err.Error() != "prefix: unknown key: ctrl+nope" {
		t.Errorf("Attach = %v", err)
	}
}

func TestSendPrefix(t *testing.T) {
	c, rec := testClient(t, "ctrl+b")
	press(c, "ctrl+b", "ctrl+b")
	checkCalls(t, "prefix twice", rec.calls, call{"client.key", keyJSON(t, "ctrl+b")})
	if c.table != "root" {
		t.Errorf("table %q", c.table)
	}

	// A prefix that is also a command key still sends itself when pressed
	// twice, and its old binding is gone.
	c, rec = testClient(t, "d")
	press(c, "d", "d")
	checkCalls(t, "prefix d twice", rec.calls, call{"client.key", keyJSON(t, "d")})
	if c.quit != nil {
		t.Errorf("quit %v", c.quit)
	}

	// With another prefix, ctrl+b is forwarded, and isn't bound after it.
	c, rec = testClient(t, "ctrl+a")
	press(c, "ctrl+b", "ctrl+a", "ctrl+b")
	checkCalls(t, "ctrl+a prefix", rec.calls, call{"client.key", keyJSON(t, "ctrl+b")})
	if c.message != "unknown command: ctrl+b" {
		t.Errorf("message %q", c.message)
	}

	// Not run by the prefix key, send-prefix sends the key parsed from
	// -prefix: from the prompt, or bound to another key.
	c, rec = testClient(t, "C-a")
	if err := runCmd(c, SrcPrompt, "send-prefix"); err != nil {
		t.Fatal(err)
	}
	checkCalls(t, "send-prefix from the prompt", rec.calls, call{"client.key", keyJSON(t, "ctrl+a")})
	rec.calls = nil
	mustBind(t, c, "prefix", "a", "send-prefix")
	press(c, "C-a", "a")
	checkCalls(t, "send-prefix on another key", rec.calls, call{"client.key", keyJSON(t, "ctrl+a")})
}

// mustBind binds key in table, as a config's bind-key will.
func mustBind(t *testing.T, c *Client, table, key, cmdline string) {
	t.Helper()
	if err := bindKey(c.tables, table, key, cmdline, ""); err != nil {
		t.Fatal(err)
	}
}

// runCmd runs a command line as src would.
func runCmd(c *Client, src Source, line string) error {
	l, err := commands.Parse(line)
	if err != nil {
		return err
	}
	return c.runList(c.newCtx(src), l)
}

func TestForwardKeysAndPaste(t *testing.T) {
	c, rec := testClient(t, "ctrl+b")
	press(c, "a")
	checkCalls(t, "forward", rec.calls, call{"client.key", keyJSON(t, "a")})

	rec.calls = nil
	c.handleInput(uv.PasteEvent{Content: "pasted"})
	checkCalls(t, "paste", rec.calls, call{"block.event", `{"block_id":"b0","event":{"payload":{"text":"pasted"},"type":"paste"},"session_id":"sess"}`})

	rec.calls = nil
	c.view.ActiveWindowID = ""
	c.handleInput(uv.PasteEvent{Content: "pasted"})
	checkCalls(t, "paste with no window", rec.calls)
}

// A typed key takes back panes another client has claimed before it is
// sent, so the pane has trex's size when the key arrives.
func TestReclaimBeforeKey(t *testing.T) {
	c, rec := testClient(t, "ctrl+b")
	c.view.Windows[0].Layers[0].Blocks[1].Owner = "rex-app"

	press(c, "ctrl+b", "c") // trex's own commands don't reclaim
	checkCalls(t, "prefix command", rec.calls, call{"session.new_window", `{"layout":` + shellJSON + `,"session_id":"sess"}`})

	rec.calls = nil
	press(c, "a")
	checkCalls(t, "typed key", rec.calls,
		call{"session.own_block", `{"block_ids":["b2"],"mode":"take","session_id":"sess"}`},
		call{"com.superlogical.terminal.resize", `{"args":{"columns":19,"rows":9},"block_id":"b2","session_id":"sess"}`},
		call{"client.key", keyJSON(t, "a")})

	// Once the view shows trex as the owner, keys go straight through.
	c.view.Windows[0].Layers[0].Blocks[1].Owner = "me"
	rec.calls = nil
	press(c, "b")
	checkCalls(t, "second key", rec.calls, call{"client.key", keyJSON(t, "b")})
}

func TestCommandArgs(t *testing.T) {
	tests := []struct {
		cmd  string
		want []call
		err  string
	}{
		{"select-window -t :1", []call{{"session.focus_window", `{"session_id":"sess","window_id":"w1"}`}}, ""},
		{"selectw -t1", []call{{"session.focus_window", `{"session_id":"sess","window_id":"w1"}`}}, ""},
		{"select-window", nil, ""},
		{"select-window -t 5", nil, ""},
		{"select-window -t x", nil, "can't find window: x"},
		{"select-window -t -1", nil, "can't find window: -1"},
		{"select-window -t +1", nil, "can't find window: +1"},
		{"split-window", []call{{"session.new_split", `{"anchor_id":"b0","direction":"vertical","focus":true,"layout":` + shellJSON + `,"session_id":"sess","side":"after"}`}}, ""},
		{"splitw -hv", []call{{"session.new_split", `{"anchor_id":"b0","direction":"horizontal","focus":true,"layout":` + shellJSON + `,"session_id":"sess","side":"after"}`}}, ""},
		{"select-pane", nil, ""},
		{"select-pane -t 3", nil, "can't find pane: 3"},
		{"select-pane -U -D", nil, "select-pane: only one of -U, -D, -L, -R, or -t"},
		{"select-pane -L -t :.+", nil, "select-pane: only one of -U, -D, -L, -R, or -t"},
		{"resize-pane", nil, ""},
		{"kill-pane; next-window", []call{{"block.close", `{"block_id":"b0","session_id":"sess","undoable":true}`}, {"session.focus_next_window", `{"session_id":"sess"}`}}, ""},
		{"select-pane -t 3; next-window", nil, "can't find pane: 3"},
	}
	for _, tt := range tests {
		c, rec := testClient(t, "ctrl+b")
		err := runCmd(c, SrcPrompt, tt.cmd)
		checkCalls(t, tt.cmd, rec.calls, tt.want...)
		if msg := fmt.Sprint(err); err != nil && msg != tt.err || err == nil && tt.err != "" {
			t.Errorf("%s: error %v, want %q", tt.cmd, err, tt.err)
		}
	}
	for _, cmd := range []string{"split-window -t 1", "resize-pane -U", "kill-pane -a", "new-window x", "detach-client -a", "select-window 1"} {
		if _, err := commands.Parse(cmd); err == nil {
			t.Errorf("Parse(%q) accepted an unsupported flag or argument", cmd)
		}
	}
}

func TestDefaultBindings(t *testing.T) {
	tables, err := defaultTables("ctrl+b")
	if err != nil {
		t.Fatal(err)
	}
	if root := tables.Find("root"); root == nil || len(root.List()) != 0 {
		t.Errorf("root table = %+v, want empty", root)
	}
	want := map[string]string{
		"d": "detach-client", "c": "new-window", "n": "next-window", "p": "previous-window",
		"%": "split-window -h", `"`: "split-window -v", "o": "select-pane -t :.+",
		"Up": "select-pane -U", "Down": "select-pane -D", "Left": "select-pane -L", "Right": "select-pane -R",
		"z": "resize-pane -Z", "x": "kill-pane", "r": "refresh-client", "C-b": "send-prefix",
		"[": "copy-mode", "PPage": "copy-mode -u",
	}
	for i := range 10 {
		want[strconv.Itoa(i)] = "select-window -t " + strconv.Itoa(i)
	}
	bs := tables.Find("prefix").List()
	if len(bs) != len(want) {
		t.Errorf("%d prefix bindings, want %d", len(bs), len(want))
	}
	for _, b := range bs {
		if b.Note == "" || len(b.Cmds) == 0 {
			t.Errorf("binding %s: %+v", b.Key, b)
		}
		for _, cmd := range b.Cmds {
			if s, err := commands.Lookup(cmd.Spec.Name); err != nil || s != cmd.Spec {
				t.Errorf("binding %s: %s isn't registered", b.Key, cmd.Spec.Name)
			}
		}
		if w, ok := want[b.Key]; !ok || b.Cmds.String() != w {
			t.Errorf("binding %s = %q, want %q", b.Key, b.Cmds.String(), w)
		}
	}

	// The prefix's binding follows -prefix, in either spelling, and wins
	// over a default binding on the same key.
	for prefix, name := range map[string]string{"C-a": "C-a", "ctrl+a": "C-a", "d": "d"} {
		tables, err := defaultTables(prefix)
		if err != nil {
			t.Fatal(err)
		}
		p := tables.Find("prefix")
		if b := p.Lookup(name); b == nil || b.Cmds.String() != "send-prefix" {
			t.Errorf("prefix %s: %s bound to %+v", prefix, name, b)
		}
		if name != "C-b" && p.Lookup("C-b") != nil {
			t.Errorf("prefix %s: C-b still bound", prefix)
		}
	}
	if _, err := defaultTables("ctrl+nope"); err == nil {
		t.Error("defaultTables accepted a bad prefix")
	}
}

func TestBindKey(t *testing.T) {
	ts := command.NewTables()
	if err := bindKey(ts, "copy-mode-vi", "ctrl+shift+left", "next-window ; previous-window", "note"); err != nil {
		t.Fatal(err)
	}
	b := ts.Find("copy-mode-vi").Lookup("C-S-Left")
	if b == nil || b.Key != "C-S-Left" || b.Cmds.String() != "next-window ; previous-window" || b.Note != "note" {
		t.Errorf("binding %+v", b)
	}
	for _, bad := range [][2]string{{"ctrl+nope", "next-window"}, {"a", "nope"}, {"S-1", "next-window"}} {
		if err := bindKey(ts, "t", bad[0], bad[1], ""); err == nil {
			t.Errorf("bindKey(%q, %q) succeeded", bad[0], bad[1])
		}
	}
}

func init() {
	// A file's own defaults, in its own table, as a mode's file will add.
	bindDefault("test-defaults", "M-j", "next-window", "from a test file")
}

func TestDefaultsFromFiles(t *testing.T) {
	c, rec := testClient(t, "ctrl+b")
	b := c.binding("test-defaults", "M-j")
	if b == nil || b.Note != "from a test file" {
		t.Fatalf("binding %+v", b)
	}
	if err := c.runList(c.newCtx(SrcKey), b.Cmds); err != nil {
		t.Fatal(err)
	}
	checkCalls(t, "default from a file", rec.calls, call{"session.focus_next_window", `{"session_id":"sess"}`})

	// A bad default fails at startup rather than going missing.
	saved := defaults
	defer func() { defaults = saved }()
	bindDefault("prefix", "ctrl+nope", "next-window", "")
	if _, err := newClient(Options{}); err == nil {
		t.Error("newClient accepted a bad default binding")
	}
}
