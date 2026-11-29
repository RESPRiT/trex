package client

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/RESPRiT/trex/internal/lineedit"
	"github.com/RESPRiT/trex/internal/render"
	"github.com/RESPRiT/trex/internal/rex"
)

// Window IDs as Rex makes them, and the default labels it gives them.
const (
	winA = "window:01a221db-2218-76ae-9e1c-f4264bce5752" // Window 4bce5752
	winB = "window:01a221db-315d-79d6-a486-a92b4597220d" // Window 4597220d
	winC = "window:01a221db-318e-7b09-9b30-fb8ed75fcd35" // labeled "editor"
	winD = "window:01a221db-31c3-72e5-a215-16e9fb0720d8" // Window fb0720d8
)

// autoView has four windows: winA (active, default label) split into
// terminals bA | bB, bA focused; winB (default label) with terminal bC;
// winC labeled "editor" with terminal bD; and winD (default label) with
// bE, a block of another creator.
func autoView() *rex.View {
	term := func(id string) rex.Block {
		return rex.Block{BlockID: id, Label: "shell", CreatorName: terminalCreator, Flavor: terminalCreator + ".shell", Owner: "me"}
	}
	one := func(id string, b rex.Block) []rex.Layer {
		return []rex.Layer{{Kind: "tiled", Layout: &rex.Node{BlockID: id}, Blocks: []rex.Block{b}}}
	}
	return &rex.View{
		Revision:       1,
		Label:          "work",
		ActiveWindowID: winA,
		Windows: []rex.Window{
			{WindowID: winA, Label: "Window 4bce5752", FocusedBlockID: "bA", Layers: []rex.Layer{{
				Kind: "tiled",
				Layout: &rex.Node{Split: &rex.Split{Direction: "horizontal", Ratio: 0.5,
					Before: rex.Node{BlockID: "bA"}, After: rex.Node{BlockID: "bB"}}},
				Blocks: []rex.Block{term("bA"), term("bB")},
			}}},
			{WindowID: winB, Label: "Window 4597220d", FocusedBlockID: "bC", Layers: one("bC", term("bC"))},
			{WindowID: winC, Label: "editor", FocusedBlockID: "bD", Layers: one("bD", term("bD"))},
			{WindowID: winD, Label: "Window fb0720d8", FocusedBlockID: "bE",
				Layers: one("bE", rex.Block{BlockID: "bE", Label: "files", CreatorName: "com.superlogical.fs", Owner: "me"})},
		},
	}
}

// procServer answers a fakeLink's process calls: names by block (a block
// not in it is refused), read when the call comes; with gate set, each
// answer then waits for a receive from it.
type procServer struct {
	mu    sync.Mutex
	names map[string]string
	errs  map[string]error // fails a block's calls with this, if set
	gate  chan struct{}
	calls []string
}

func (s *procServer) serve(l *fakeLink) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.answerFn[processMethod] = func(b []byte) (string, error) {
		var a struct {
			SessionID string         `json:"session_id"`
			BlockID   string         `json:"block_id"`
			Args      map[string]any `json:"args"`
		}
		if err := json.Unmarshal(b, &a); err != nil || a.SessionID != "sess" || a.Args == nil || len(a.Args) != 0 {
			return "", &rex.APIError{Code: "bad_request", Message: string(b)}
		}
		s.mu.Lock()
		s.calls = append(s.calls, a.BlockID)
		name, ok := s.names[a.BlockID]
		err := s.errs[a.BlockID]
		gate := s.gate
		s.mu.Unlock()
		if gate != nil {
			<-gate
		}
		if err != nil {
			return "", err
		}
		if !ok {
			return "", &rex.APIError{Code: "not_found", Message: "no such terminal"}
		}
		return processJSON(name), nil
	}
}

func (s *procServer) set(block, name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.names[block] = name
}

func (s *procServer) asked() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.calls...)
}

// autoClient is testClient on autoView, its process calls answered by a
// procServer with names, and the calls of the first view answered.
func autoClient(t *testing.T, names map[string]string) (*Client, *fakeLink, *procServer) {
	t.Helper()
	c, rec := testClient(t, "ctrl+b")
	srv := &procServer{names: names}
	srv.serve(rec)
	c.view = autoView()
	setWin(c, c.view.ActiveWindowID)
	for _, b := range []string{"bA", "bB", "bC", "bD", "bE"} {
		c.panes[b] = &paneState{}
	}
	c.applyView()
	synctest.Wait()
	pump(c)
	rec.calls = nil
	return c, rec, srv
}

// shownNames is the status line's window names.
func shownNames(c *Client) []string {
	var out []string
	for _, w := range c.statusModel().Windows {
		out = append(out, w.Label)
	}
	return out
}

func wantNames(t *testing.T, c *Client, want ...string) {
	t.Helper()
	if got := shownNames(c); !slices.Equal(got, want) {
		t.Errorf("names %q, want %q", got, want)
	}
}

func TestIsDefaultWindowLabel(t *testing.T) {
	const id = "window:01a221db-2218-76ae-9e1c-c55dd4de2287"
	for _, tc := range []struct {
		id, label string
		want      bool
	}{
		{id, "Window d4de2287", true},
		{id, "Window d4de228", false},   // too short
		{id, "Window d4de22877", false}, // too long
		{id, "Window 5dd4de2287", false},
		{id, "Window D4DE2287", false}, // Rex's are lowercase
		{id, "window d4de2287", false},
		{id, "Window  d4de2287", false},
		{id, "Window 4bce5752", false}, // another window's
		{id, "", false},
		{id, "shell", false},
		{"w1", "Window w1", false}, // an ID shorter than 8
		{"", "Window ", false},
		{"window:ABCDEF12", "Window ABCDEF12", true}, // the rule is the ID's own characters
	} {
		w := rex.Window{WindowID: tc.id, Label: tc.label}
		if got := isDefaultWindowLabel(&w); got != tc.want {
			t.Errorf("%q with label %q: %v, want %v", tc.id, tc.label, got, tc.want)
		}
	}
}

// longPath is a 300-byte path to a program, as Bazel or Nix might run.
var longPath = strings.Repeat("/dddddddddd", 26) + "/longprogramname_sleep"[:300-286]

// A window with Rex's default label is called after its focused pane's
// foreground process, asked once per focused terminal block of such
// windows: not for a labeled window, nor a block of another creator. The
// name is the program's (invoked_path's last element, else name), not
// argv0. Until it is known, or with none, the block's label stands in.
func TestAutoNameShown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, rec, srv := autoClient(t, map[string]string{"bA": "zsh", "bB": "top", "bC": "vim", "bD": "less"})
		wantNames(t, c, "zsh", "vim", "editor", "files")
		if got := srv.asked(); !slices.Equal(slices.Sorted(slices.Values(got)), []string{"bA", "bC"}) {
			t.Errorf("asked %q, want bA and bC once each", got)
		}
		if c.message != "" || len(rec.calls) != 0 {
			t.Errorf("message %q, calls %v", c.message, rec.calls)
		}
		// The title follows.
		if got := c.titleString(); got != "work:0:zsh" {
			t.Errorf("title %q", got)
		}

		// The name from argv0, as tmux's automatic-rename has it, and the
		// fallbacks. (What Rex reported on a private server.)
		for _, tc := range []struct {
			fg   any
			want string
		}{
			{map[string]any{"name": "vim.basic", "invoked_path": "/usr/bin/vim", "argv0": "vim"}, "vim"},
			{map[string]any{"name": "python3.12", "argv0": "python3", "script": "/x/y.py"}, "python3"},
			{map[string]any{"name": "dash", "argv0": "/bin/sh"}, "sh"},
			{map[string]any{"name": "sleep", "argv0": "fakename"}, "fakename"},
			{map[string]any{"name": "sleep", "argv0": "./mysleep"}, "mysleep"},
			{map[string]any{"name": "my prog", "argv0": "./my prog"}, "my"},
			{map[string]any{"name": "zsh", "argv0": "-zsh"}, "zsh"},
			{map[string]any{"name": "bash-5.2", "argv0": "--  bash -l"}, "bash"},
			{map[string]any{"name": "zsh"}, "zsh"},
			// An argv0 the server cut (at argv0Limit) partway through a
			// path: its last element is a fragment, so name stands in.
			{map[string]any{"name": "longprogramname_", "argv0": longPath[:argv0Limit]}, "longprogramname_"},
			{map[string]any{"name": "longprogramname_", "argv0": longPath}, "longprogramname_"}, // uncut, too long
			{map[string]any{"name": "prog", "argv0": "/short/prog " + strings.Repeat("x", 300)[:argv0Limit-12]}, "prog"},
			{map[string]any{"name": "\u202ez\u200bsh"}, "zsh"},     // name filtered too                 // no argv0
			{map[string]any{"name": "top", "argv0": "- "}, "top"},  // nothing left of argv0
			{map[string]any{"name": "dir", "argv0": "/x/"}, "dir"}, // nor here
			{nil, "dir"}, // no foreground: the name known stays
			{map[string]any{"name": "   ", "argv0": "\u200b"}, "shell"}, // blank
			{map[string]any{"name": ""}, "shell"},
			{nil, "shell"},
		} {
			b, _ := json.Marshal(map[string]any{"block_id": "bA", "creator_name": terminalCreator, "name": "process_changed",
				"payload": map[string]any{"generation": 9, "foreground": tc.fg}})
			c.handleEvent(rex.Event{Session: "sess", Type: "block_event", Payload: b})
			if got := shownNames(c)[0]; got != tc.want {
				t.Errorf("foreground %v: %q, want %q", tc.fg, got, tc.want)
			}
		}
		// Without a block label, the default label stands in.
		c.view.Windows[0].Layers[0].Blocks[0].Label = ""
		if got := shownNames(c)[0]; got != "Window 4bce5752" {
			t.Errorf("no block label: %q", got)
		}
	})
}

// An event changes the name, and makes a frame only if the name shown
// changes: a focused block's, to a new name. It costs no call. One for a
// block not focused is kept, for when focus moves there.
func TestAutoNameEvent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, rec, srv := autoClient(t, map[string]string{"bA": "zsh", "bC": "zsh"})
		for _, tc := range []struct {
			block, name string
			dirty       bool
			names       []string
		}{
			{"bA", "sleep", true, []string{"sleep", "zsh", "editor", "files"}},
			{"bA", "sleep", false, []string{"sleep", "zsh", "editor", "files"}},
			{"bC", "vim", true, []string{"sleep", "vim", "editor", "files"}}, // a window not shown
			{"bB", "top", false, []string{"sleep", "vim", "editor", "files"}},
			{"bD", "less", true, []string{"sleep", "vim", "editor", "files"}}, // focused, though its label wins
			{"bA", "", false, []string{"sleep", "vim", "editor", "files"}},    // none: kept
		} {
			c.dirty = false
			c.handleEvent(procEvent(tc.block, 2, tc.name))
			if c.dirty != tc.dirty {
				t.Errorf("%s %q: dirty %v, want %v", tc.block, tc.name, c.dirty, tc.dirty)
			}
			wantNames(t, c, tc.names...)
		}
		synctest.Wait()
		if n := len(srv.asked()); n != 2 || len(rec.calls) != 0 || c.message != "" {
			t.Errorf("%d calls, Go calls %v, message %q", n, rec.calls, c.message)
		}
		// Focus moves to bB: its name is known, no call.
		c.view.Windows[0].FocusedBlockID = "bB"
		c.applyView()
		synctest.Wait()
		pump(c)
		if n := len(srv.asked()); n != 2 || shownNames(c)[0] != "top" {
			t.Errorf("focus on bB: %d calls, names %q", n, shownNames(c))
		}
	})
}

// A reply to a call sent before an event counts for nothing: the event
// is newer. A reply with no event since is taken.
func TestAutoNameReplyOlderThanEvent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _ := testClient(t, "ctrl+b")
		srv := &procServer{names: map[string]string{"bA": "zsh", "bC": "zsh"}, gate: make(chan struct{})}
		srv.serve(c.link.(*fakeLink))
		c.view = autoView()
		setWin(c, c.view.ActiveWindowID)
		for _, b := range []string{"bA", "bB", "bC", "bD", "bE"} {
			c.panes[b] = &paneState{}
		}
		c.applyView()
		synctest.Wait()
		if n := len(srv.asked()); n != 2 {
			t.Fatalf("%d calls", n)
		}
		c.handleEvent(procEvent("bA", 5, "vim"))
		srv.gate <- struct{}{}
		srv.gate <- struct{}{}
		synctest.Wait()
		pump(c)
		wantNames(t, c, "vim", "zsh", "editor", "files")
		// The view again asks nothing: both are known.
		c.applyView()
		synctest.Wait()
		if n := len(srv.asked()); n != 2 {
			t.Errorf("%d calls after another view", n)
		}
	})
}

// A refused call is logged, not shown, and not repeated by later views;
// an event still names the block. A block of another creator gets no
// call.
func TestAutoNameRefused(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, rec, srv := autoClient(t, map[string]string{"bC": "zsh"}) // bA refused
		for range 3 {
			c.applyView()
			synctest.Wait()
			pump(c)
		}
		if got := srv.asked(); len(got) != 2 || slices.Contains(got, "bE") {
			t.Errorf("asked %q, want bA and bC once", got)
		}
		if c.message != "" || len(rec.calls) != 0 {
			t.Errorf("message %q, calls %v", c.message, rec.calls)
		}
		wantNames(t, c, "shell", "zsh", "editor", "files")
		c.handleEvent(procEvent("bA", 3, "make"))
		wantNames(t, c, "make", "zsh", "editor", "files")
	})
}

// Focus that moves to a pane not yet known asks once, and the name
// follows it; moving back asks nothing.
func TestAutoNameFocusMoves(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, srv := autoClient(t, map[string]string{"bA": "zsh", "bB": "htop", "bC": "zsh"})
		for _, tc := range []struct {
			focus, name string
			calls       int
		}{
			{"bB", "htop", 3},
			{"bB", "htop", 3},
			{"bA", "zsh", 3},
			{"bB", "htop", 3},
		} {
			c.view.Windows[0].FocusedBlockID = tc.focus
			c.applyView()
			synctest.Wait()
			pump(c)
			if got := shownNames(c)[0]; got != tc.name || len(srv.asked()) != tc.calls {
				t.Errorf("focus %s: name %q, calls %q; want %q, %d", tc.focus, got, srv.asked(), tc.name, tc.calls)
			}
			if got := c.titleString(); got != "work:0:"+tc.name {
				t.Errorf("focus %s: title %q", tc.focus, got)
			}
		}
	})
}

// A block gone from the view is forgotten, even with its call out; a
// window renamed to Rex's default asks for its block then; one renamed
// to anything else shows that.
func TestAutoNamePruneAndRename(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, srv := autoClient(t, map[string]string{"bA": "zsh", "bC": "zsh", "bD": "less"})
		c.handleEvent(procEvent("bB", 2, "top"))
		v := autoView()
		v.Windows = v.Windows[:2]
		v.Windows[0].Layers[0].Blocks = v.Windows[0].Layers[0].Blocks[:1]
		v.Windows[0].Layers[0].Layout = &rex.Node{BlockID: "bA"}
		c.view = v
		setWin(c, c.view.ActiveWindowID)
		c.applyView()
		if _, ok := c.procs.blocks["bB"]; ok || len(c.procs.blocks) != 2 {
			t.Errorf("entries %v, want bA and bC", c.procs.blocks)
		}
		// rename-window ''
		v = autoView()
		v.Windows[2].Label = "Window d75fcd35"
		c.view = v
		setWin(c, c.view.ActiveWindowID)
		c.applyView()
		synctest.Wait()
		pump(c)
		wantNames(t, c, "zsh", "zsh", "less", "files")
		if got := srv.asked(); len(got) != 3 || got[2] != "bD" {
			t.Errorf("asked %q", got)
		}
		c.view.Windows[0].Label = "work"
		wantNames(t, c, "work", "zsh", "less", "files")
	})
}

// A dropped process_changed asks again, once the call out (if any) is
// answered; others of the terminal's dropped events don't.
func TestAutoNameEventDropped(t *testing.T) {
	dropped := func(block, name string) rex.Event {
		b, _ := json.Marshal(map[string]any{"event_type": "block_event", "session_id": "sess", "block_id": block,
			"creator_name": terminalCreator, "block_event_name": name, "size": 2000000})
		return rex.Event{Type: "event_dropped", Payload: b}
	}
	synctest.Test(t, func(t *testing.T) {
		c, _, srv := autoClient(t, map[string]string{"bA": "zsh", "bC": "zsh"})
		c.handleEvent(dropped("bA", "bell"))
		synctest.Wait()
		if n := len(srv.asked()); n != 2 {
			t.Fatalf("%d calls after a dropped bell", n)
		}
		srv.set("bA", "cargo")
		c.handleEvent(dropped("bA", "process_changed"))
		synctest.Wait()
		pump(c)
		if got := srv.asked(); len(got) != 3 || got[2] != "bA" || shownNames(c)[0] != "cargo" {
			t.Fatalf("asked %q, names %q", got, shownNames(c))
		}
		// Two more while a call is out: one call now, one after it.
		srv.mu.Lock()
		srv.gate = make(chan struct{})
		srv.mu.Unlock()
		c.handleEvent(dropped("bA", "process_changed"))
		synctest.Wait()
		c.handleEvent(dropped("bA", "process_changed"))
		c.handleEvent(dropped("bA", "process_changed"))
		synctest.Wait()
		if n := len(srv.asked()); n != 4 {
			t.Fatalf("%d calls with one out, want 4", n)
		}
		srv.set("bA", "rustc")
		srv.gate <- struct{}{}
		synctest.Wait()
		pump(c)
		synctest.Wait()
		srv.gate <- struct{}{}
		synctest.Wait()
		pump(c)
		if n := len(srv.asked()); n != 5 || shownNames(c)[0] != "rustc" {
			t.Errorf("%d calls, names %q; want 5, rustc", n, shownNames(c))
		}
	})
}

// A process name is text from the pane's machine: it is filtered as a
// title is when stored, so no control, bidirectional, invisible or tag
// character reaches the status line or the title, and it is cut at
// render.MaxTitle bytes.
func TestAutoNameHostile(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, _ := autoClient(t, map[string]string{"bA": "zsh", "bC": "zsh"})
		c.opts.Titles = true
		name := "\x1b]2;pwned\a\u202e\u200bev\U000E0041\U000E0042il\u009b" + strings.Repeat("x", 300)
		c.handleEvent(procEvent("bA", 2, name))
		mustDraw(t, c)
		f := c.r.(*fakeScreen).frames[0]
		var row strings.Builder
		for x := range c.w {
			cell := f.At(x, c.h-1)
			for _, r := range cell.Text {
				if lineedit.IsControl(r) {
					t.Fatalf("status line cell %d holds %q", x, cell.Text)
				}
			}
			row.WriteString(cell.Text)
		}
		t.Logf("status line %q", row.String())
		if !strings.Contains(row.String(), "0:]2;pwnedevilxxx") || strings.ContainsAny(row.String(), "\u202e\u200b\U000E0041\U000E0042") {
			t.Errorf("status line %q", row.String())
		}
		seqs := sent(c)
		if len(seqs) != 1 {
			t.Fatalf("sent %q", seqs)
		}
		if n := c.procName("bA"); len(n) > render.MaxTitle || len(n) < render.MaxTitle-4 {
			t.Errorf("stored name of %d bytes, want TitleText's cut", len(n))
		}
		title, ok := strings.CutPrefix(seqs[0], render.TitlePush+"\x1b]2;")
		title, ok2 := strings.CutSuffix(title, "\a")
		if !ok || !ok2 || strings.ContainsFunc(title, func(r rune) bool {
			return lineedit.IsControl(r) || strings.ContainsRune("\u202e\u200b\U000E0041\U000E0042", r)
		}) ||
			len(title) > render.MaxTitle || !strings.HasPrefix(title, "work:0:]2;pwnedevilxxx") {
			t.Errorf("title %q", seqs[0])
		}
	})
}

// However fast events come, a focused block's name costs at most a
// frame per 8 ms (the loop's frame timer) and no call; the title, at
// most one per titleInterval.
func TestAutoNameStorm(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, _ := loopClient(t, autoNamed, func(f *fakeRex) { f.layout.ActiveWindowID = winB })
		c.opts.Titles = true
		f.setProc("b1", "zsh")
		startLoop(t, c)
		settle(time.Second)
		calls := len(f.procCallsSeen())
		var frames0, sent0 int
		onLoop(t, c, func() {
			frames0, sent0 = len(c.r.(*fakeScreen).frames), len(c.r.(*fakeScreen).sent)
		})
		start := time.Now()
		for i := range 2000 { // 2000 events in a second
			// The name changes every 10 ms, out of step with the frames.
			name := "true"
			if i/20%2 == 1 {
				name = "zsh"
			}
			f.setProc("b1", name)
			if i%4 == 3 {
				settle(2 * time.Millisecond)
			}
		}
		settle(time.Second)
		elapsed := time.Since(start)
		var frames, titles int
		onLoop(t, c, func() {
			frames = len(c.r.(*fakeScreen).frames) - frames0
			titles = len(c.r.(*fakeScreen).sent) - sent0
		})
		t.Logf("%d events: %d frames, %d titles in %v", 2000, frames, titles, elapsed)
		if max := int(elapsed/(8*time.Millisecond)) + 2; frames > max || frames == 0 {
			t.Errorf("%d frames in %v, want 1 to %d", frames, elapsed, max)
		}
		if n := len(f.procCallsSeen()); n != calls {
			t.Errorf("%d calls during the storm", n-calls)
		}
		if max := int(elapsed/titleInterval) + 2; titles > max || titles == 0 {
			t.Errorf("%d titles sent in %v, want at most %d", titles, elapsed, max)
		}
		onLoop(t, c, func() {
			if got := shownNames(c)[1]; got != "zsh" {
				t.Errorf("after the storm: %q", got)
			}
		})
	})
}

// autoNamed gives the fake server's second window (w1, with b1) Rex's
// default label and makes its blocks terminals. (The first window's
// label names the view's revision.)
func autoNamed(f *fakeRex) {
	w := &f.layout.Windows[1]
	w.WindowID, w.Label = winB, "Window 4597220d"
	for li := range f.layout.Windows {
		for _, l := range f.layout.Windows[li].Layers {
			for bi := range l.Blocks {
				l.Blocks[bi].CreatorName = terminalCreator
			}
		}
	}
}

// A new connection, resumed or not, may have missed events: every name
// is asked again (the old one shown until the answer comes), and a call
// the old connection lost is forgotten, never counted as a command that
// may not have run, and nothing is flashed.
func TestAutoNameReconnect(t *testing.T) {
	for _, forget := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			c, f, l := loopClient(t, autoNamed)
			f.procs = map[string]string{"b0": "zsh", "b1": "zsh"} // no events yet
			startLoop(t, c)
			settle(time.Second)
			if got := f.procCallsSeen(); !slices.Equal(got, []string{"b1"}) {
				t.Fatalf("asked %q, want b1", got)
			}
			onLoop(t, c, func() {
				if got := shownNames(c)[1]; got != "zsh" {
					t.Errorf("at attach: %q", got)
				}
			})
			// Missed while down: b1 now runs vim. A call out on the old
			// connection is lost with it.
			l.mu.Lock()
			l.hang[processMethod] = true
			l.mu.Unlock()
			f.setProc("b1", "vim") // emitted to l before the drop
			onLoop(t, c, func() {
				if got := shownNames(c)[1]; got != "vim" {
					t.Errorf("before the drop: %q", got)
				}
				c.handleEvent(rex.Event{Type: "event_dropped", Payload: json.RawMessage(
					`{"event_type":"block_event","session_id":"sess","block_id":"b1","block_event_name":"process_changed"}`)})
			})
			synctest.Wait()
			f.mu.Lock()
			f.procs["b1"] = "less" // changed without an event reaching anyone
			f.mu.Unlock()
			f.setPlan(dialStep{forget: forget})
			l.drop()
			synctest.Wait()
			onLoop(t, c, func() {
				if got := shownNames(c)[1]; got != "vim" {
					t.Errorf("while down: %q", got)
				}
			})
			settle(15 * time.Second) // the old call times out meanwhile
			// Answered: the first, and the one on the new connection; the
			// one the drop lost hung.
			if got := f.procCallsSeen(); !slices.Equal(got, []string{"b1", "b1"}) {
				t.Errorf("answered %q, want b1 twice", got)
			}
			if procs := slices.DeleteFunc(l.requested(), func(m string) bool { return m != processMethod }); len(procs) != 2 {
				t.Errorf("old connection: requests %q, want process twice", l.requested())
			}
			onLoop(t, c, func() {
				if got := shownNames(c)[1]; got != "less" {
					t.Errorf("after reconnecting (forget %v): %q", forget, got)
				}
				if c.message != "" || c.rc.lost != 0 || c.rc.down || c.link.Resumed() == forget {
					t.Errorf("message %q, lost %d, down %v, resumed %v", c.message, c.rc.lost, c.rc.down, c.link.Resumed())
				}
			})
		})
	}
}

// eventDropped is the server's event_dropped for block's process_changed.
func eventDropped(block string) rex.Event {
	b, _ := json.Marshal(map[string]any{"event_type": "block_event", "session_id": "sess", "block_id": block,
		"creator_name": terminalCreator, "block_event_name": "process_changed"})
	return rex.Event{Type: "event_dropped", Payload: b}
}

// A null foreground says nothing of the process. During the first call
// it leaves the call's reply to count; for a block with no name and no
// call out, it marks the block stale, so the next view asks once if the
// block is focused. Events never ask themselves.
func TestAutoNameNullForeground(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// (a) A null while the first call is out.
		c, _ := testClient(t, "ctrl+b")
		srv := &procServer{names: map[string]string{"bA": "zsh", "bB": "top", "bC": "zsh"}, gate: make(chan struct{})}
		srv.serve(c.link.(*fakeLink))
		c.view = autoView()
		setWin(c, c.view.ActiveWindowID)
		for _, b := range []string{"bA", "bB", "bC", "bD", "bE"} {
			c.panes[b] = &paneState{}
		}
		c.applyView()
		synctest.Wait()
		c.handleEvent(procEvent("bA", 2, ""))
		srv.gate <- struct{}{}
		srv.gate <- struct{}{}
		synctest.Wait()
		pump(c)
		wantNames(t, c, "zsh", "zsh", "editor", "files")
		c.applyView() // bA is known: nothing to ask
		synctest.Wait()
		pump(c)
		if n := len(srv.asked()); n != 2 {
			t.Fatalf("%d calls after the reply, want 2", n)
		}

		// (b) Nulls for a block never asked about (bB, not focused): no
		// call, however many; focus moving there asks once.
		srv.mu.Lock()
		srv.gate = nil
		srv.mu.Unlock()
		for range 100 {
			c.handleEvent(procEvent("bB", 3, ""))
		}
		synctest.Wait()
		if n := len(srv.asked()); n != 2 {
			t.Fatalf("%d calls after nulls for bB, want 2", n)
		}
		c.view.Windows[0].FocusedBlockID = "bB"
		for range 3 {
			c.applyView()
			synctest.Wait()
			pump(c)
		}
		if got := srv.asked(); len(got) != 3 || got[2] != "bB" || shownNames(c)[0] != "top" {
			t.Errorf("focus on bB: asked %q, names %q", got, shownNames(c))
		}
		// A null for a block with a name keeps it, and asks nothing.
		for range 100 {
			c.handleEvent(procEvent("bB", 4, ""))
		}
		c.applyView()
		synctest.Wait()
		pump(c)
		if n := len(srv.asked()); n != 3 || shownNames(c)[0] != "top" {
			t.Errorf("nulls for a named block: %d calls, names %q", n, shownNames(c))
		}
	})
}

// A call that fails without the server refusing it (a timeout) keeps the
// name and asks again at the next view, once; a refusal forgets the
// name and isn't asked again.
func TestAutoNameCallFails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, rec, srv := autoClient(t, map[string]string{"bA": "zsh", "bC": "zsh"})
		srv.mu.Lock()
		srv.errs = map[string]error{"bA": context.DeadlineExceeded}
		srv.mu.Unlock()
		c.handleEvent(eventDropped("bA"))
		synctest.Wait()
		pump(c)
		if n := len(srv.asked()); n != 3 || shownNames(c)[0] != "zsh" {
			t.Fatalf("after a timeout: %d calls, names %q", n, shownNames(c))
		}
		c.applyView()
		synctest.Wait()
		pump(c)
		if n := len(srv.asked()); n != 4 || shownNames(c)[0] != "zsh" {
			t.Fatalf("the next view: %d calls, names %q; want 4, zsh", n, shownNames(c))
		}
		srv.mu.Lock()
		srv.errs = map[string]error{"bA": &rex.APIError{Code: "not_found", Message: "gone"}}
		srv.mu.Unlock()
		for range 3 {
			c.applyView()
			synctest.Wait()
			pump(c)
		}
		if n := len(srv.asked()); n != 5 || shownNames(c)[0] != "shell" {
			t.Errorf("after a refusal: %d calls, names %q; want 5, shell", n, shownNames(c))
		}
		if c.message != "" || len(rec.calls) != 0 {
			t.Errorf("message %q, calls %v", c.message, rec.calls)
		}
	})
}

// rex.Conn fails a call out with ErrConnLost before the loop learns the
// connection is gone (connLost). The name stays shown while down, nothing
// is flashed or counted as a lost command, and the block is asked once on
// the new connection, resumed or not.
func TestAutoNameLostBeforeConnLost(t *testing.T) {
	for _, forget := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			c, f, l := loopClient(t, autoNamed)
			f.procs = map[string]string{"b0": "zsh", "b1": "zsh"}
			startLoop(t, c)
			settle(time.Second)
			l.mu.Lock()
			l.errs[processMethod] = rex.ErrConnLost
			l.mu.Unlock()
			onLoop(t, c, func() { c.handleEvent(eventDropped("b1")) })
			synctest.Wait()
			onLoop(t, c, func() {
				e := c.procs.blocks["b1"]
				if e == nil || !e.stale || e.ask != 0 || !c.online() || shownNames(c)[1] != "zsh" {
					t.Errorf("after ErrConnLost, still connected: entry %+v, online %v, names %q", e, c.online(), shownNames(c))
				}
			})
			f.mu.Lock()
			f.procs["b1"] = "less"
			f.mu.Unlock()
			f.setPlan(dialStep{forget: forget})
			l.drop()
			synctest.Wait()
			onLoop(t, c, func() {
				if got := shownNames(c)[1]; got != "zsh" || !c.rc.down {
					t.Errorf("while down: %q, down %v", got, c.rc.down)
				}
			})
			settle(5 * time.Second)
			nl := f.newest()
			if procs := slices.DeleteFunc(nl.requested(), func(m string) bool { return m != processMethod }); nl == l || len(procs) != 1 {
				t.Errorf("new connection: requests %q, want process once", nl.requested())
			}
			onLoop(t, c, func() {
				if got := shownNames(c)[1]; got != "less" {
					t.Errorf("after reconnecting (forget %v): %q", forget, got)
				}
				if c.message != "" || c.rc.lost != 0 || c.rc.down || c.link.Resumed() == forget {
					t.Errorf("message %q, lost %d, down %v, resumed %v", c.message, c.rc.lost, c.rc.down, c.link.Resumed())
				}
			})
		})
	}
}

// A reply that names no process (null) keeps a known name and settles;
// with no name, it leaves the block stale, so the next view asks once.
func TestAutoNameNullReply(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, srv := autoClient(t, map[string]string{"bA": "zsh", "bC": ""}) // bC: null
		wantNames(t, c, "zsh", "shell", "editor", "files")
		if e := c.procs.blocks["bC"]; e == nil || !e.stale || e.ask != 0 {
			t.Fatalf("bC after a null reply: %+v, want stale", e)
		}
		srv.set("bC", "vim")
		for range 3 {
			c.applyView()
			synctest.Wait()
			pump(c)
		}
		if got := srv.asked(); len(got) != 3 || got[2] != "bC" {
			t.Fatalf("asked %q, want bC again once", got)
		}
		wantNames(t, c, "zsh", "vim", "editor", "files")
		// A known name survives a null reply (to a dropped event's call)
		// and asks nothing more.
		srv.set("bA", "")
		c.handleEvent(eventDropped("bA"))
		synctest.Wait()
		pump(c)
		for range 3 {
			c.applyView()
			synctest.Wait()
			pump(c)
		}
		if n := len(srv.asked()); n != 4 {
			t.Errorf("%d calls, want 4", n)
		}
		wantNames(t, c, "zsh", "vim", "editor", "files")
	})
}

// An event during a call wins over the call's refusal; and an event that
// names a stale block settles it, so the next view asks nothing.
func TestAutoNameEventWinsAndSettles(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, srv := autoClient(t, map[string]string{"bA": "zsh", "bC": "zsh"})
		srv.mu.Lock()
		srv.gate = make(chan struct{})
		srv.errs = map[string]error{"bA": &rex.APIError{Code: "not_found", Message: "gone"}}
		srv.mu.Unlock()
		c.handleEvent(eventDropped("bA"))
		synctest.Wait()
		c.handleEvent(procEvent("bA", 5, "vim"))
		srv.gate <- struct{}{}
		synctest.Wait()
		pump(c)
		wantNames(t, c, "vim", "zsh", "editor", "files")

		// A timeout leaves bA stale; an event names it before the next
		// view, which then asks nothing.
		srv.mu.Lock()
		srv.gate = nil
		srv.errs = map[string]error{"bA": context.DeadlineExceeded}
		srv.mu.Unlock()
		c.handleEvent(eventDropped("bA"))
		synctest.Wait()
		pump(c)
		if e := c.procs.blocks["bA"]; e == nil || !e.stale {
			t.Fatalf("after a timeout: %+v, want stale", e)
		}
		n := len(srv.asked())
		c.handleEvent(procEvent("bA", 6, "make"))
		c.applyView()
		synctest.Wait()
		pump(c)
		if got := len(srv.asked()); got != n {
			t.Errorf("%d calls after an event named the block", got-n)
		}
		wantNames(t, c, "make", "zsh", "editor", "files")
	})
}
