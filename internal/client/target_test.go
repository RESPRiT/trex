package client

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/RESPRiT/trex/internal/command"
	"github.com/RESPRiT/trex/internal/rex"
)

// targetView has three windows. w0, "editor", has b0 beside b1 over b2
// in its layout, and two floating layers: b3 alone, then b4 beside b5;
// b1 is focused. w1, "edit2", has only b6. w2 has no label but shows
// its focused block's, "logs": b7 over b8, b8 focused.
func targetView() *rex.View {
	leaf := func(id string) rex.Node { return rex.Node{BlockID: id} }
	split := func(dir string, a, b rex.Node) rex.Node {
		return rex.Node{Split: &rex.Split{Direction: dir, Ratio: 0.5, Before: a, After: b}}
	}
	node := func(n rex.Node) *rex.Node { return &n }
	blocks := func(ids ...string) []rex.Block {
		var bs []rex.Block
		for _, id := range ids {
			bs = append(bs, rex.Block{BlockID: id})
		}
		return bs
	}
	return &rex.View{
		Label:          "work",
		ActiveWindowID: "w0",
		Windows: []rex.Window{
			{WindowID: "w0", Label: "editor", FocusedBlockID: "b1", Layers: []rex.Layer{
				{Kind: "tiled", Layout: node(split("horizontal", leaf("b0"), split("vertical", leaf("b1"), leaf("b2")))), Blocks: blocks("b0", "b1", "b2")},
				{Kind: "floating", Layout: node(leaf("b3")), Blocks: blocks("b3")},
				{Kind: "floating", Layout: node(split("horizontal", leaf("b4"), leaf("b5"))), Blocks: blocks("b4", "b5")},
			}},
			{WindowID: "w1", Label: "edit2", FocusedBlockID: "b6", Layers: []rex.Layer{
				{Kind: "tiled", Layout: node(leaf("b6")), Blocks: blocks("b6")},
			}},
			{WindowID: "w2", FocusedBlockID: "b8", Layers: []rex.Layer{
				{Kind: "tiled", Layout: node(split("vertical", leaf("b7"), leaf("b8"))), Blocks: []rex.Block{{BlockID: "b7"}, {BlockID: "b8", Label: "logs"}}},
			}},
		},
	}
}

// plainLabel is the shown name of a window with no process names known.
var plainLabel = (&Client{sessionState: newSessionState("sess", nil)}).windowLabel

// testEnv returns an env over v whose current window is v's window cur (-1
// for none) and current pane pane ("" for that window's focused one).
func testEnv(v *rex.View, cur int, pane string) *targetEnv {
	e := &targetEnv{view: v, session: "sess", label: plainLabel}
	if cur >= 0 {
		e.cur = &v.Windows[cur]
		e.pane = e.cur.FocusedBlockID
		if pane != "" {
			e.pane = pane
		}
	}
	return e
}

func TestPaneOrder(t *testing.T) {
	v := targetView()
	for i, want := range [][]string{{"b0", "b1", "b2", "b3", "b4", "b5"}, {"b6"}, {"b7", "b8"}} {
		if got := paneOrder(&v.Windows[i]); !slices.Equal(got, want) {
			t.Errorf("paneOrder(w%d) = %v, want %v", i, got, want)
		}
	}
	// The tiled layer comes first wherever it is listed; a layer with no
	// layout gives its blocks as listed; an empty one gives none.
	w := rex.Window{Layers: []rex.Layer{
		{Kind: "floating", Blocks: []rex.Block{{BlockID: "f1"}, {BlockID: "f2"}}},
		{Kind: "floating"},
		{Kind: "tiled", Layout: &rex.Node{BlockID: "t"}},
	}}
	if got := paneOrder(&w); !slices.Equal(got, []string{"t", "f1", "f2"}) {
		t.Errorf("paneOrder = %v", got)
	}
	if got := paneOrder(&rex.Window{}); len(got) != 0 {
		t.Errorf("paneOrder(empty) = %v", got)
	}
}

func TestFindWindow(t *testing.T) {
	tests := []struct {
		target string
		cur    int    // current window, -1 for none
		want   string // window ID, or the error
	}{
		// Current, index, session.
		{"", 0, "w0"},
		{"", 2, "w2"},
		{":", 1, "w1"},
		{"0", 2, "w0"},
		{"2", 0, "w2"},
		{"01", 0, "w1"},
		{":1", 0, "w1"},
		{"work:2", 0, "w2"},
		{"sess:2", 0, "w2"},
		{"work:", 1, "w1"},
		{"=1", 0, "w1"},
		{":=2", 0, "w2"},
		{"=", 1, "w1"},
		{":=", 2, "w2"},
		{"3", 0, "can't find window: 3"},
		{":9", 0, "can't find window: 9"},
		{":=9", 0, "can't find window: 9"},
		{"99999999999999999999", 0, "can't find window: 99999999999999999999"},
		{"nosuch:1", 0, "can't find session: nosuch"},
		{"nosuch:", 0, "can't find session: nosuch"},
		{"wor:1", 0, "can't find session: wor"},
		{"WORK:1", 0, "can't find session: WORK"},
		// Names: exact, unique prefix, ambiguous, = exact only.
		{"editor", 2, "w0"},
		{"edit2", 0, "w1"},
		{"edito", 2, "w0"},
		{"edi", 0, "can't find window: edi"},
		{"edit", 0, "can't find window: edit"},
		{"=edit", 0, "can't find window: edit"},
		{"=edit2", 0, "w1"},
		{"=edito", 0, "can't find window: edito"},
		{"=edit", 0, "can't find window: edit"},
		{"logs", 0, "w2"},
		{"lo", 0, "w2"},
		{":logs", 0, "w2"},
		{"work:log", 0, "w2"},
		{"window", 0, "can't find window: window"},
		{"Logs", 0, "can't find window: Logs"},
		{"logs.1", 0, "can't find window: logs.1"},
		{"1.0", 0, "can't find window: 1.0"},
		// Tokens.
		{"{start}", 2, "w0"},
		{"^", 2, "w0"},
		{":^", 2, "w0"},
		{"{end}", 0, "w2"},
		{"$", 0, "can't find session: $"}, // tmux's: a lone $ is a session ID
		{":$", 0, "w2"},
		{"{next}", 0, "w1"},
		{"+", 1, "w2"},
		{"+", 2, "w0"},
		{"{previous}", 0, "w2"},
		{"-", 1, "w0"},
		{"+2", 2, "w1"},
		{"-2", 0, "w1"},
		{"+5", 0, "w2"},
		{"-5", 0, "w1"},
		{"+3", 1, "w1"},
		{"+0", 1, "w1"},
		{"-0", 1, "w1"},
		{"+99999999999999999999", 0, "can't find window: +99999999999999999999"},
		{":+1", 0, "w1"},
		{"{last}", 0, "can't find window: !"},
		{":{last}", 0, "can't find window: !"},
		{"={last}", 0, "can't find window: {last}"},
		{"!", 0, "can't find window: !"},
		{"=+", 0, "can't find window: +"},
		{"=^", 0, "can't find window: ^"},
		{"+x", 0, "can't find window: +x"},
		{"+-1", 0, "can't find window: +-1"},
		{"::1", 0, "can't find window: :1"},
		{":1:2", 0, "can't find window: 1:2"},
		// No current window.
		{"", -1, "can't find window: "},
		{"+", -1, "can't find window: +"},
		{"{previous}", -1, "can't find window: -"},
		{"{next}", -1, "can't find window: +"},
		{"1", -1, "w1"},
		{"editor", -1, "w0"},
		// Unsupported.
		{"@1", 0, "can't find window: @1"},
		{"@1.0", 0, "can't find window: @1.0"},
		{"%0", 0, "can't find pane: %0"},
		{"$0", 0, "can't find session: $0"},
		{"$x", 0, "can't find session: $x"},
		{"$0:1", 0, "can't find session: $0"},
		{":@1", 0, "can't find window: @1"},
		{":%0", 0, "can't find window: %0"},
		{":$0", 0, "can't find window: $0"},
		{"~", 0, "no marked target"},
		{"{marked}", 0, "no marked target"},
		{":~", 0, "can't find window: ~"},
		{":{marked}", 0, "can't find window: {marked}"},
		{"{left-of}", 0, "can't find window: {left-of}"},
		{"{top}", 0, "can't find window: {top}"},
		{"{", 0, "can't find window: {"},
		{"ed*", 0, "can't find window: ed*"},
		{"edit?", 0, "can't find window: edit?"},
		{"other:1", 0, "can't find session: other"},
	}
	for _, tt := range tests {
		v := targetView()
		w, err := findWindow(testEnv(v, tt.cur, ""), tt.target)
		got := ""
		switch {
		case err != nil:
			got = err.Error()
		case w != nil:
			got = w.WindowID
			if !inView(v, w) {
				t.Errorf("findWindow(%q): %s isn't in the view", tt.target, got)
			}
		}
		if got != tt.want {
			t.Errorf("findWindow(%q) in w%d = %q, want %q", tt.target, tt.cur, got, tt.want)
		}
		if err != nil && w != nil {
			t.Errorf("findWindow(%q) = %v and %v", tt.target, w.WindowID, err)
		}
	}
}

func TestFindPane(t *testing.T) {
	tests := []struct {
		target string
		cur    int    // current window, -1 for none
		pane   string // current pane, "" for the window's focused one
		want   string // "window block", or the error
	}{
		// Current pane.
		{"", 0, "", "w0 b1"},
		{"", 0, "b4", "w0 b4"},
		{".", 0, "b2", "w0 b2"},
		{":", 0, "b2", "w0 b2"},
		{":.", 0, "b2", "w0 b2"},
		{"work:.", 2, "", "w2 b8"},
		// A window's focused pane, or the current one in the current window.
		{":1", 0, "", "w1 b6"},
		{":0", 0, "b3", "w0 b3"},
		{":2", 0, "", "w2 b8"},
		{"2.", 0, "", "w2 b8"},
		{":logs", 0, "", "w2 b8"},
		{":edit2.", 0, "", "w1 b6"},
		// Indexes, in paneOrder: layout, then floating layers.
		{".0", 0, "", "w0 b0"},
		{".3", 0, "", "w0 b3"},
		{".5", 0, "", "w0 b5"},
		{":.4", 0, "", "w0 b4"},
		{":2.0", 0, "", "w2 b7"},
		{"2.1", 0, "", "w2 b8"},
		{"logs.0", 0, "", "w2 b7"},
		{"work:logs.0", 1, "", "w2 b7"},
		{"sess:1.0", 0, "", "w1 b6"},
		{"=2.0", 0, "", "w2 b7"},
		{":0.7", 0, "", "can't find pane: 7"},
		{".7", 0, "", "can't find pane: 7"},
		{".6", 0, "", "can't find pane: 6"},
		{":1.1", 0, "", "can't find pane: 1"},
		{".99999999999999999999", 0, "", "can't find pane: 99999999999999999999"},
		{".x", 0, "", "can't find pane: x"},
		{":0.x", 0, "", "can't find pane: x"},
		// Offsets, from the current pane in the current window and from
		// the focused pane elsewhere, wrapping.
		{".+", 0, "", "w0 b2"},
		{".{next}", 0, "b5", "w0 b0"},
		{".-", 0, "b0", "w0 b5"},
		{".{previous}", 0, "", "w0 b0"},
		{".+3", 0, "b4", "w0 b1"},
		{".-8", 0, "b1", "w0 b5"},
		{":.+", 0, "", "w0 b2"},
		{":2.+", 0, "", "w2 b7"},
		{":2.-1", 0, "", "w2 b7"},
		{":1.+7", 0, "", "w1 b6"},
		{".+99999999999999999999", 0, "", "can't find pane: +99999999999999999999"},
		{".!", 0, "", "can't find pane: !"},
		{".{last}", 0, "", "can't find pane: !"},
		// The last '.' splits.
		{"a.b.0", 0, "", "can't find window: a.b"},
		{":9.0", 0, "", "can't find window: 9"},
		{"9.0", 0, "", "can't find window: 9"},
		{":9.", 0, "", "can't find window: 9"},
		{":9", 0, "", "can't find window: 9"},
		{":x.0", 0, "", "can't find window: x"},
		{"edit.0", 0, "", "can't find window: edit"},
		{"nosuch:0.1", 0, "", "can't find session: nosuch"},
		{"a:b:c", 0, "", "can't find session: a"},
		{":1:2.0", 0, "", "can't find window: 1:2"},
		// Bare: a ppart in the current window, else a wpart.
		{"1", 0, "", "w0 b1"},
		{"4", 0, "", "w0 b4"},
		{"1", 2, "", "w2 b8"},
		{"2", 2, "", "w2 b8"},
		{"0", 1, "", "w1 b6"},
		{"1", 1, "", "w1 b6"},
		{"2", 1, "", "w2 b8"},
		{"7", 0, "", "can't find pane: 7"},
		{"+", 0, "", "w0 b2"},
		{"-", 2, "", "w2 b7"},
		{"+1", 1, "", "w1 b6"},
		{"edit2", 0, "", "w1 b6"},
		{"logs", 0, "", "w2 b8"},
		{"lo", 0, "", "w2 b8"},
		{"^", 2, "", "w0 b1"},
		{"$", 0, "", "can't find session: $"},
		{"{start}", 2, "", "can't find pane: {start}"},
		{"{end}", 0, "", "can't find pane: {end}"},
		{"=logs", 0, "", "can't find pane: =logs"},
		{"=1", 0, "", "can't find pane: =1"},
		{"{x", 0, "", "can't find pane: {x"},
		{"edi", 0, "", "can't find pane: edi"},
		{"nosuch", 0, "", "can't find pane: nosuch"},
		{"!", 0, "", "can't find pane: !"},
		{"{last}", 0, "", "can't find pane: !"},
		// No current window: absolute forms only.
		{"", -1, "", "can't find pane: "},
		{".", -1, "", "can't find window: "},
		{".+", -1, "", "can't find window: "},
		{"+", -1, "", "can't find pane: +"},
		{"1", -1, "", "w1 b6"},
		{"2.0", -1, "", "w2 b7"},
		// Unsupported.
		{"%0", 0, "", "can't find pane: %0"},
		{"%0.1", 0, "", "can't find window: %0"},
		{".%0", 0, "", "can't find pane: %0"},
		{"@1", 0, "", "can't find window: @1"},
		{"$0", 0, "", "can't find session: $0"},
		{"~", 0, "", "no marked target"},
		{"{marked}", 0, "", "no marked target"},
		{"{left-of}", 0, "", "can't find pane: {left-of}"},
		{".{top}", 0, "", "can't find pane: {top}"},
		{":0.{left-of}", 0, "", "can't find pane: {left-of}"},
		{"b1", 0, "", "can't find pane: b1"},
	}
	for _, tt := range tests {
		v := targetView()
		w, b, err := findPane(testEnv(v, tt.cur, tt.pane), tt.target)
		got := ""
		switch {
		case err != nil:
			got = err.Error()
			if w != nil || b != "" {
				t.Errorf("findPane(%q) = %v, %q and %v", tt.target, w, b, err)
			}
		default:
			got = w.WindowID + " " + b
			if !inView(v, w) || !slices.Contains(paneOrder(w), b) {
				t.Errorf("findPane(%q) = %s, not in the view", tt.target, got)
			}
		}
		if got != tt.want {
			t.Errorf("findPane(%q) in w%d at %q = %q, want %q", tt.target, tt.cur, tt.pane, got, tt.want)
		}
	}
}

// The not-found errors are notFoundErrors, the marked target's isn't.
func TestTargetErrorKinds(t *testing.T) {
	e := testEnv(targetView(), 0, "")
	for _, tt := range []struct {
		target, kind string
	}{{"9", "window"}, {"x:1", "session"}, {"@1", "window"}, {"%1", "pane"}, {"$1", "session"}} {
		_, err := findWindow(e, tt.target)
		if nf := (*notFoundError)(nil); !errors.As(err, &nf) || nf.kind != tt.kind {
			t.Errorf("findWindow(%q) = %v, want a %s notFoundError", tt.target, err, tt.kind)
		}
	}
	if _, err := findWindow(e, "~"); !errors.Is(err, errNoMarkedTarget) {
		t.Errorf("findWindow(~) = %v", err)
	}
}

func TestTargetLast(t *testing.T) {
	v := targetView()
	e := testEnv(v, 0, "")
	var asked []string
	e.lastWindow = func() *rex.Window { return &v.Windows[2] }
	e.lastPane = func(w *rex.Window) string {
		asked = append(asked, w.WindowID)
		return map[string]string{"w0": "b4", "w2": "b7"}[w.WindowID]
	}
	for target, want := range map[string]string{
		"!": "w2", "{last}": "w2", ":!": "w2", "work:{last}": "w2", "=!": "can't find window: !",
	} {
		w, err := findWindow(e, target)
		if got := winOrErr(w, err); got != want {
			t.Errorf("findWindow(%q) = %q, want %q", target, got, want)
		}
	}
	for target, want := range map[string]string{
		".!": "w0 b4", ".{last}": "w0 b4", ":2.!": "w2 b7", "!.!": "w2 b7", "!": "w0 b4", "!.": "w2 b8",
		":1.!": "can't find pane: !",
	} {
		w, b, err := findPane(e, target)
		if got := paneOrErr(w, b, err); got != want {
			t.Errorf("findPane(%q) = %q, want %q", target, got, want)
		}
	}
	if !slices.Contains(asked, "w1") {
		t.Errorf("lastPane was asked about %v", asked)
	}

	// Bare ! falls back to the last window when the current window has
	// no last pane.
	e.lastPane = func(*rex.Window) string { return "" }
	if w, b, err := findPane(e, "!"); paneOrErr(w, b, err) != "w2 b8" {
		t.Errorf("findPane(!) = %q", paneOrErr(w, b, err))
	}

	// A last window or pane that has left the view (or a pane of
	// another window) is not found; the window returned is the view's.
	gone := rex.Window{WindowID: "w9"}
	e.lastWindow = func() *rex.Window { return &gone }
	e.lastPane = func(*rex.Window) string { return "b6" }
	if w, err := findWindow(e, "!"); winOrErr(w, err) != "can't find window: !" {
		t.Errorf("gone last window: %q", winOrErr(w, err))
	}
	if w, b, err := findPane(e, ".!"); paneOrErr(w, b, err) != "can't find pane: !" {
		t.Errorf("last pane in another window: %q", paneOrErr(w, b, err))
	}
	cp := v.Windows[1]
	e.lastWindow = func() *rex.Window { return &cp }
	if w, err := findWindow(e, "!"); err != nil || w != &v.Windows[1] {
		t.Errorf("a copy of w1: %v, %v", w, err)
	}
}

// Bare {last} is bare !, as tmux shortens it before its fallback: the
// last pane, else the last window's focused pane, else not found.
func TestBareLastIsBang(t *testing.T) {
	for _, tc := range []struct {
		name     string
		lastPane string // in w0, the current window
		lastWin  int    // -1 for none
		want     string
	}{
		{"last pane", "b4", 2, "w0 b4"},
		{"last pane, no last window", "b4", -1, "w0 b4"},
		{"last window only", "", 2, "w2 b8"},
		{"neither", "", -1, "can't find pane: !"},
	} {
		v := targetView()
		e := testEnv(v, 0, "")
		e.lastPane = func(*rex.Window) string { return tc.lastPane }
		e.lastWindow = func() *rex.Window {
			if tc.lastWin < 0 {
				return nil
			}
			return &v.Windows[tc.lastWin]
		}
		for _, target := range []string{"!", "{last}"} {
			w, b, err := findPane(e, target)
			if got := paneOrErr(w, b, err); got != tc.want {
				t.Errorf("%s: findPane(%q) = %q, want %q", tc.name, target, got, tc.want)
			}
		}
	}
}

// Several windows showing the same name: exactly one wins, else none,
// and a prefix doesn't count once a name matches exactly.
func TestFindWindowDuplicateNames(t *testing.T) {
	v := &rex.View{Windows: []rex.Window{{WindowID: "a", Label: "x"}, {WindowID: "b", Label: "x"}, {WindowID: "c", Label: "xy"}}}
	e := testEnv(v, 0, "")
	for target, want := range map[string]string{
		"x": "can't find window: x", "=x": "can't find window: x", "xy": "c", "=xy": "c", "xyz": "can't find window: xyz",
	} {
		w, err := findWindow(e, target)
		if got := winOrErr(w, err); got != want {
			t.Errorf("findWindow(%q) = %q, want %q", target, got, want)
		}
	}
	// A unique prefix when nothing matches exactly; = needs exact.
	v.Windows[1].Label = "xz"
	v.Windows[0].Label = "q"
	for target, want := range map[string]string{
		"x": "can't find window: x", "xz": "b", "q": "a", "=x": "can't find window: x",
	} {
		w, err := findWindow(e, target)
		if got := winOrErr(w, err); got != want {
			t.Errorf("findWindow(%q) = %q, want %q", target, got, want)
		}
	}
	// An all-digit target is an index while that window exists; its name
	// counts only past the last index.
	v.Windows[2].Label = "1"
	if w, err := findWindow(e, "1"); winOrErr(w, err) != "b" {
		t.Errorf("findWindow(1) = %q", winOrErr(w, err))
	}
}

// All-digit names: the index first, then the name, as in tmux.
func TestFindWindowDigitNames(t *testing.T) {
	v := &rex.View{Windows: []rex.Window{{WindowID: "a", Label: "5"}, {WindowID: "b", Label: "x"}, {WindowID: "c", Label: "2"}, {WindowID: "d", Label: "70"}}}
	e := testEnv(v, 0, "")
	for target, want := range map[string]string{
		"5":                    "a", // no window 5: the name
		"=5":                   "a",
		":5":                   "a",
		"2":                    "c", // window 2 is index 2, named "2" too
		"0":                    "a",
		"7":                    "can't find window: 7", // digits are never a prefix
		"70":                   "d",
		"=7":                   "can't find window: 7",
		"9":                    "can't find window: 9",
		"99999999999999999999": "can't find window: 99999999999999999999",
	} {
		if w, err := findWindow(e, target); winOrErr(w, err) != want {
			t.Errorf("findWindow(%q) = %q, want %q", target, winOrErr(w, err), want)
		}
	}
	// A window named "2" at index 0 doesn't hide window 2.
	v.Windows[0].Label = "2"
	v.Windows[2].Label = "z"
	if w, err := findWindow(e, "2"); winOrErr(w, err) != "c" {
		t.Errorf("findWindow(2) = %q", winOrErr(w, err))
	}
	// The pane side is unchanged: digits past the last pane aren't a name.
	v.Windows[1].Layers = []rex.Layer{{Kind: "tiled", Layout: &rex.Node{BlockID: "p"}}}
	v.Windows[1].FocusedBlockID = "p"
	if w, b, err := findPane(e, "x.5"); paneOrErr(w, b, err) != "can't find pane: 5" {
		t.Errorf("findPane(x.5) = %q", paneOrErr(w, b, err))
	}
}

// A mistyped index never reaches a window whose name it begins: -t 12
// with windows a, b and 123 is not found (tmux 3.4 picks 123), for a
// window target and a bare pane target alike.
func TestDigitsNeverPrefix(t *testing.T) {
	v := &rex.View{Windows: []rex.Window{
		{WindowID: "a", Label: "a"}, {WindowID: "b", Label: "b"},
		{WindowID: "c", Label: "123", FocusedBlockID: "p", Layers: []rex.Layer{{Kind: "tiled", Layout: &rex.Node{BlockID: "p"}}}},
	}}
	e := testEnv(v, 0, "")
	for target, want := range map[string]string{"12": "can't find window: 12", "=12": "can't find window: 12", "123": "c", "=123": "c", "1": "b", "12a": "can't find window: 12a"} {
		if w, err := findWindow(e, target); winOrErr(w, err) != want {
			t.Errorf("findWindow(%q) = %q, want %q", target, winOrErr(w, err), want)
		}
	}
	for target, want := range map[string]string{"12": "can't find pane: 12", "123": "c p"} {
		if w, b, err := findPane(e, target); paneOrErr(w, b, err) != want {
			t.Errorf("findPane(%q) = %q, want %q", target, paneOrErr(w, b, err), want)
		}
	}
}

// A target starting with { is never a name.
func TestFindWindowBraceName(t *testing.T) {
	v := &rex.View{Windows: []rex.Window{{WindowID: "a", Label: "{x}y"}}}
	e := testEnv(v, 0, "")
	for _, target := range []string{"{x", "{x}y", ":{x"} {
		if w, err := findWindow(e, target); err == nil {
			t.Errorf("findWindow(%q) = %v", target, w.WindowID)
		}
	}
	if w, err := findWindow(e, "={x}y"); winOrErr(w, err) != "a" {
		t.Errorf("findWindow(={x}y) = %q", winOrErr(w, err))
	}
}

func TestFindSingleWindowPane(t *testing.T) {
	v := &rex.View{Label: "s", Windows: []rex.Window{{WindowID: "w", FocusedBlockID: "p", Layers: []rex.Layer{{Kind: "tiled", Layout: &rex.Node{BlockID: "p"}, Blocks: []rex.Block{{BlockID: "p"}}}}}}}
	e := testEnv(v, 0, "")
	for _, target := range []string{"", "0", "+", "-", "+7", "-7", "^", ":$", "{end}", "s:", "window", "w"} {
		if w, err := findWindow(e, target); winOrErr(w, err) != "w" {
			t.Errorf("findWindow(%q) = %q", target, winOrErr(w, err))
		}
	}
	for _, target := range []string{"", ".", "0", ".0", ".+", ".-3", "+", "s:0.0", "window"} {
		if w, b, err := findPane(e, target); paneOrErr(w, b, err) != "w p" {
			t.Errorf("findPane(%q) = %q", target, paneOrErr(w, b, err))
		}
	}
}

// A session with no windows, or a window with no panes: every form
// fails, none panics.
func TestFindEmpty(t *testing.T) {
	forms := []string{"", ":", ".", ":.", "0", ":0", "+", "-", "+3", "^", "$", "{end}", "!", "x", "=x", ".0", ".+", "s:0.0", "nosuch:", "@1", "%1", "$1", "~"}
	empty := &rex.View{Label: "s"}
	for _, e := range []*targetEnv{testEnv(empty, -1, ""), {view: nil, label: plainLabel}} {
		for _, target := range forms {
			if w, err := findWindow(e, target); err == nil {
				t.Errorf("findWindow(%q) in no windows = %v", target, w)
			}
			if w, b, err := findPane(e, target); err == nil {
				t.Errorf("findPane(%q) in no windows = %v, %q", target, w, b)
			}
		}
	}
	// Tokens are named in their short forms.
	for target, want := range map[string]string{"{start}": "can't find window: ^", ":{end}": "can't find window: $", "{next}": "can't find window: +"} {
		if w, err := findWindow(testEnv(empty, -1, ""), target); winOrErr(w, err) != want {
			t.Errorf("findWindow(%q) in no windows = %q, want %q", target, winOrErr(w, err), want)
		}
	}
	paneless := &rex.View{Label: "s", Windows: []rex.Window{{WindowID: "w", Layers: []rex.Layer{{Kind: "tiled"}}}}}
	e := testEnv(paneless, 0, "")
	for _, target := range forms {
		if w, b, err := findPane(e, target); err == nil {
			t.Errorf("findPane(%q) in no panes = %v, %q", target, w, b)
		}
	}
	if w, err := findWindow(e, "+"); winOrErr(w, err) != "w" {
		t.Errorf("findWindow(+) = %q", winOrErr(w, err))
	}
	if w, b, err := findPane(e, ":0"); paneOrErr(w, b, err) != "can't find pane: " {
		t.Errorf("findPane(:0) = %q", paneOrErr(w, b, err))
	}
}

func FuzzFindTarget(f *testing.F) {
	for _, s := range []string{"", ":", ".", "0", ":1.0", "work:logs.1", "+", "-9", "{end}", "=edit", "!", ".!", "a.b.c", "::", "$", "$1", "%1", "@1", "~", "{left-of}", "+99999999999999999999", "-0", "=", ":="} {
		f.Add(s, uint64(1))
	}
	f.Fuzz(func(t *testing.T, target string, seed uint64) {
		v := randomView(rand.New(rand.NewPCG(seed, seed>>7)))
		r := rand.New(rand.NewPCG(seed>>3, seed))
		cur := -1
		if len(v.Windows) > 0 && r.IntN(4) > 0 {
			cur = r.IntN(len(v.Windows))
		}
		pane := ""
		if cur >= 0 {
			if o := paneOrder(&v.Windows[cur]); len(o) > 0 && r.IntN(2) == 0 {
				pane = o[r.IntN(len(o))]
			}
		}
		e := testEnv(v, cur, pane)
		e.lastWindow = func() *rex.Window {
			if len(v.Windows) == 0 || r.IntN(3) == 0 {
				return nil
			}
			w := v.Windows[r.IntN(len(v.Windows))] // a copy
			return &w
		}
		e.lastPane = func(w *rex.Window) string { return fmt.Sprintf("b%d", r.IntN(8)) }
		if w, err := findWindow(e, target); err == nil && !inView(v, w) {
			t.Fatalf("findWindow(%q) = %v, not in the view", target, w)
		} else if err != nil && w != nil {
			t.Fatalf("findWindow(%q) = %v and %v", target, w, err)
		}
		w, b, err := findPane(e, target)
		switch {
		case err == nil && (!inView(v, w) || !slices.Contains(paneOrder(w), b)):
			t.Fatalf("findPane(%q) = %v, %q, not in the view", target, w, b)
		case err != nil && (w != nil || b != ""):
			t.Fatalf("findPane(%q) = %v, %q and %v", target, w, b, err)
		}
	})
}

// randomView is a view of up to four windows of up to four layers, each
// a random tree of up to a few blocks or none, with random labels drawn
// from a few that share prefixes.
func randomView(r *rand.Rand) *rex.View {
	labels := []string{"", "a", "ab", "abc", "1", "x.y", "a:b", "+", "!"}
	v := &rex.View{Label: labels[r.IntN(len(labels))]}
	n := 0
	var tree func(depth int) *rex.Node
	tree = func(depth int) *rex.Node {
		if depth > 2 || r.IntN(3) == 0 {
			n++
			return &rex.Node{BlockID: fmt.Sprintf("b%d", n)}
		}
		return &rex.Node{Split: &rex.Split{Before: *tree(depth + 1), After: *tree(depth + 1)}}
	}
	for i := range r.IntN(5) {
		w := rex.Window{WindowID: fmt.Sprintf("w%d", i), Label: labels[r.IntN(len(labels))]}
		for j := range r.IntN(4) {
			l := rex.Layer{Kind: "floating"}
			if j == 0 {
				l.Kind = "tiled"
			}
			if r.IntN(4) > 0 {
				l.Layout = tree(0)
			}
			w.Layers = append(w.Layers, l)
		}
		if o := paneOrder(&w); len(o) > 0 && r.IntN(4) > 0 {
			w.FocusedBlockID = o[r.IntN(len(o))]
		}
		v.Windows = append(v.Windows, w)
	}
	return v
}

// inView reports whether w points into v's windows.
func inView(v *rex.View, w *rex.Window) bool {
	for i := range v.Windows {
		if w == &v.Windows[i] {
			return true
		}
	}
	return false
}

func winOrErr(w *rex.Window, err error) string {
	if err != nil {
		return err.Error()
	}
	return w.WindowID
}

func paneOrErr(w *rex.Window, b string, err error) string {
	if err != nil {
		return err.Error()
	}
	return strings.TrimSpace(w.WindowID + " " + b)
}

// windowSeen is the window test-window-record saw (Ctx.Window), or its
// error.
var windowSeen []string

func init() {
	commands.Register(command.Spec{Name: "test-window-record", Flags: "t:"}, func(x *Ctx, a *command.Args) error {
		w, err := x.Window(a)
		windowSeen = append(windowSeen, winOrErr(w, err))
		return nil
	})
}

// Commands resolve -t through the grammar. testView: w0 ("one") has
// b0 | b2, b0 focused, and is active; w1 shows "zsh" and has b1.
func TestTargetCommands(t *testing.T) {
	focusW1 := []call{{"session.focus_window", `{"session_id":"sess","window_id":"w1"}`}}
	tests := []struct {
		cmd  string
		want []call
		err  string
	}{
		{"select-window -t +", focusW1, ""},
		{"select-window -t -", focusW1, ""},
		{"select-window -t zsh", focusW1, ""},
		{"select-window -t z", focusW1, ""},
		{"select-window -t work:1", focusW1, ""},
		{"select-window -t sess:$", focusW1, ""},
		{"select-window -t one", nil, ""}, // the window shown: nothing
		{"select-window -t nosuch:1", nil, "can't find session: nosuch"},
		{"select-window -t !", nil, "can't find window: !"},
		{"select-window -t {left-of}", nil, "can't find window: {left-of}"},
		{"select-pane -t .1", []call{{"session.focus_block", `{"block_id":"b2","session_id":"sess"}`}}, ""},
		{"select-pane -t 1", []call{{"session.focus_block", `{"block_id":"b2","session_id":"sess"}`}}, ""},
		{"select-pane -t :1.0", []call{{"session.focus_block", `{"block_id":"b1","session_id":"sess"}`}}, ""},
		{"select-pane -t .-", []call{{"session.focus_block", `{"block_id":"b2","session_id":"sess"}`}}, ""},
		{"select-pane -t .0", nil, ""},
		{"select-pane -t :.+", []call{{"session.focus_next_pane", `{"session_id":"sess","wrap":true}`}}, ""},
		{"select-pane -t :0.7", nil, "can't find pane: 7"},
		{"select-pane -t %1", nil, "can't find pane: %1"},
		{"select-pane -t '~'", nil, "no marked target"}, // quoted: ~ alone is $HOME, as in tmux
		{"kill-pane -t .1", []call{{"block.close", `{"block_id":"b2","session_id":"sess","undoable":true}`}}, ""},
		{"killp -t zsh", []call{{"block.close", `{"block_id":"b1","session_id":"sess","undoable":true}`}}, ""},
		{"kill-pane -t 7", nil, "can't find pane: 7"},
		{"split-window -h -t :1", []call{{"session.new_split", `{"anchor_id":"b1","direction":"horizontal","focus":true,"layout":` + shellJSON + `,"session_id":"sess","side":"after"}`}}, ""},
		{"splitw -t .1", []call{{"session.new_split", `{"anchor_id":"b2","direction":"vertical","focus":true,"layout":` + shellJSON + `,"session_id":"sess","side":"after"}`}}, ""},
		{"split-window -t nosuch:", nil, "can't find session: nosuch"},
		{"resize-pane -Z -t .1", []call{{"session.zoom_block", `{"block_id":"b2","session_id":"sess","zoom":true}`}}, ""},
		{"resizep -Z -t 1.0", []call{{"session.zoom_block", `{"session_id":"sess","window_id":"w1"}`}}, ""},
		{"resize-pane -Z -t .0", []call{{"session.zoom_block", `{"session_id":"sess","window_id":"w0"}`}}, ""},
		{"resize-pane -t .1", nil, ""},
		{"resize-pane -Z -t .5", nil, "can't find pane: 5"},
	}
	for _, tt := range tests {
		c, rec := testClient(t, "ctrl+b")
		err := runCmd(c, SrcPrompt, tt.cmd)
		checkCalls(t, tt.cmd, selectedAsFocus(c, "w0", rec.calls), tt.want...)
		if msg := fmt.Sprint(err); err != nil && msg != tt.err || err == nil && tt.err != "" {
			t.Errorf("%s: error %v, want %q", tt.cmd, err, tt.err)
		}
	}
}

// selectedAsFocus is calls but resizes, and for a command that made no
// other call but changed trex's window from before, the focusWin call
// that stood for the change when it was a session.focus_window (it is
// trex's alone now: ownwin.go).
func selectedAsFocus(c *Client, before string, calls []call) []call {
	out := withoutResizes(calls)
	if len(out) == 0 && c.win != before {
		out = append(out, focusWin(c.win))
	}
	return out
}

// resize-pane -Z toggles the zoom of the target's layer, naming the
// window for its focused block, so focus and the active window stay, and
// letting the server toggle. w0 gets floating layers with b3 and b4: its
// panes 2 and 3.
func TestResizePaneZoomTargets(t *testing.T) {
	tests := []struct {
		name                     string
		focused, tiled, floating string // w0's focused block, tiled zoom, zoomed_block_id
		target, want             string
	}{
		{"focused, unzoomed", "b0", "", "", ".0", `{"session_id":"sess","window_id":"w0"}`},
		{"other pane", "b0", "", "", ".1", `{"block_id":"b2","session_id":"sess","zoom":true}`},
		{"layout zoomed", "b0", "b0", "b0", ".0", `{"session_id":"sess","window_id":"w0"}`},
		{"layout zoomed, floating pane", "b0", "b0", "b0", ".2", `{"block_id":"b3","session_id":"sess","zoom":true}`},
		{"floating zoomed", "b3", "", "b3", ".2", `{"session_id":"sess","window_id":"w0"}`},
		{"floating focused", "b3", "", "", ".2", `{"session_id":"sess","window_id":"w0"}`},
		{"floating focused, layout zoomed", "b3", "b0", "", ".2", `{"session_id":"sess","window_id":"w0"}`},
		{"layout zoomed behind focused floating", "b3", "b0", "", ".0", `{"block_id":"b0","session_id":"sess","zoom":false}`},
		{"in another window", "b0", "", "", "1.0", `{"session_id":"sess","window_id":"w1"}`},
		{"other floating pane, floating zoomed", "b3", "", "b3", ".3", `{"block_id":"b4","session_id":"sess","zoom":false}`},
		{"other floating pane", "b0", "", "", ".3", `{"block_id":"b4","session_id":"sess","zoom":true}`},
	}
	for _, tt := range tests {
		c, rec := testClient(t, "ctrl+b")
		w := &c.view.Windows[0]
		w.Layers = append(w.Layers, rex.Layer{Kind: "floating", Layout: &rex.Node{BlockID: "b3"}, Blocks: []rex.Block{{BlockID: "b3"}}},
			rex.Layer{Kind: "floating", Layout: &rex.Node{BlockID: "b4"}, Blocks: []rex.Block{{BlockID: "b4"}}})
		w.FocusedBlockID, w.TiledZoomedBlockID, w.ZoomedBlockID = tt.focused, tt.tiled, tt.floating
		if err := runCmd(c, SrcPrompt, "resize-pane -Z -t "+tt.target); err != nil {
			t.Errorf("%s: %v", tt.name, err)
		}
		checkCalls(t, tt.name, rec.calls, call{"session.zoom_block", tt.want})
	}
}

// select-pane -t :.+ is the server's focus_next_pane only without a Ctx
// pane; with one it counts from that pane, as .+ does.
func TestSelectPaneNextFromCtxPane(t *testing.T) {
	c, rec := testClient(t, "ctrl+b")
	if err := runCmd(c, SrcPrompt, "select-pane -t :.+"); err != nil {
		t.Fatal(err)
	}
	checkCalls(t, "no Ctx pane", rec.calls, call{"session.focus_next_pane", `{"session_id":"sess","wrap":true}`})

	for _, target := range []string{":.+", ".+"} {
		c, rec = testClient(t, "ctrl+b")
		setWin(c, "w1") // trex's window changed since
		l, err := commands.Parse("select-pane -t " + target)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.runList(c.newCtx(SrcPrompt, withPane("b0")), l); err != nil {
			t.Fatal(err)
		}
		checkCalls(t, target+" from b0", rec.calls, call{"session.focus_block", `{"block_id":"b2","session_id":"sess"}`})
	}
}

// if-shell -F -t judges the pane the grammar names.
func TestIfShellTarget(t *testing.T) {
	for _, tc := range []struct {
		line string
		want []call
		err  string
	}{
		{`if -F -t :1.0 '#{pane_in_mode}' test-next-window test-previous-window`, []call{nextW}, ""},
		{`if -F -t 1 '#{pane_in_mode}' test-next-window test-previous-window`, []call{prevW}, ""}, // pane 1 of w0: b2
		{`if -F -t zsh '#{pane_in_mode}' test-next-window test-previous-window`, []call{nextW}, ""},
		{`if -F '#{pane_in_mode}' test-next-window test-previous-window`, []call{prevW}, ""},
		{`if -F -t :0.7 1 test-next-window`, nil, "if-shell: can't find pane: 7"},
		{`if -F -t nosuch:1 1 test-next-window`, nil, "if-shell: can't find session: nosuch"},
	} {
		c, rec := testClient(t, "ctrl+b")
		c.paneModes["b1"] = &fakePaneMode{table: "copy-mode-vi"}
		err := runCmd(c, SrcPrompt, tc.line)
		if (err == nil) != (tc.err == "") || err != nil && err.Error() != tc.err {
			t.Errorf("%s: error %v, want %q", tc.line, err, tc.err)
		}
		checkCalls(t, tc.line, rec.calls, tc.want...)
	}
}

// Two quick prefix z presses, before any reply or view, send two
// toggles: the second isn't a repeat of the first's zoom on.
func TestZoomTwiceBeforeView(t *testing.T) {
	c, rec := testClient(t, "ctrl+b")
	press(c, "ctrl+b", "z", "ctrl+b", "z")
	toggle := call{"session.zoom_block", `{"session_id":"sess","window_id":"w0"}`}
	checkCalls(t, "prefix z twice", rec.calls, toggle, toggle)
}

// copy-mode -t and send-keys -X -t act on the pane named, in whichever
// window, keeping send-keys' errors.
func TestTargetCopyMode(t *testing.T) {
	c, _ := copyClient(t)
	setWin(c, "w1")
	if err := run(t, c, "copy-mode -t 0.0"); err != nil {
		t.Fatal(err)
	}
	copyModeOf(t, c, "b0")
	for line, want := range map[string]string{
		"send-keys -X -t :1.0 cancel": "send-keys: not in a mode",
		"send-keys -X -t 0.9 cancel":  "can't find pane: 9",
		"copy-mode -t :1":             "copy-mode: pane not ready",
	} {
		if err := run(t, c, line); err == nil || err.Error() != want {
			t.Errorf("%s: %v, want %s", line, err, want)
		}
	}
	if err := run(t, c, "send-keys -X -t one.0 cancel"); err != nil || c.paneModes["b0"] != nil {
		t.Errorf("cancel: %v, mode %v", err, c.paneModes["b0"])
	}
}

// A prompt's template acts on the window the prompt was opened in, even
// once trex's window has changed: without -t, and relative to it with
// -t.
func TestPromptTemplateWindow(t *testing.T) {
	c, rec := testClient(t, "ctrl+b")
	windowSeen = nil
	t.Cleanup(func() { windowSeen = nil })
	openPrompt(t, c, `command-prompt "test-window-record ; select-window -t +"`)
	setWin(c, "w1") // the window changed since the prompt opened
	rec.calls = nil
	press(c, "Enter")
	pump(c)
	if !slices.Equal(windowSeen, []string{"w0"}) {
		t.Errorf("template saw %v", windowSeen)
	}
	checkCalls(t, "select-window -t +", selectedAsFocus(c, "w0", rec.calls), focusWin("w1"))

	// The pane it was opened on gone, the template fails.
	windowSeen = nil
	setWin(c, "w0")
	openPrompt(t, c, `command-prompt "test-window-record"`)
	c.view.Windows[0].Layers[0].Layout = &rex.Node{BlockID: "b2"}
	c.view.Windows[0].Layers[0].Blocks = c.view.Windows[0].Layers[0].Blocks[1:]
	c.view.Windows[0].FocusedBlockID = "b2"
	press(c, "Enter")
	pump(c)
	if !slices.Equal(windowSeen, []string{"the pane this was for has closed"}) {
		t.Errorf("template saw %v", windowSeen)
	}
}

// A prompt's kill-pane -t 1 whose pane closed before it ran kills
// nothing: bare 1 is pane 1 of that pane's window, not window 1.
func TestPromptKillPaneClosed(t *testing.T) {
	c, rec := testClient(t, "ctrl+b")
	c.view.Windows[0].FocusedBlockID = "b2"
	openPrompt(t, c, `command-prompt "kill-pane -t 1"`)
	w := &c.view.Windows[0]
	w.Layers[0].Layout = &rex.Node{BlockID: "b0"}
	w.Layers[0].Blocks = w.Layers[0].Blocks[:1] // b2 leaves
	w.FocusedBlockID = "b0"
	rec.calls = nil
	press(c, "Enter")
	pump(c)
	checkCalls(t, "kill-pane -t 1", rec.calls)
	if c.message != "the pane this was for has closed" {
		t.Errorf("message %q", c.message)
	}
}

// Name targets match the shown name, an automatic one included: winA and
// winB (default labels) are named after their programs; "123" is never
// reached by -t 12 (digits are never a prefix), only by its full name.
func TestTargetAutomaticNames(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, rec, _ := autoClient(t, map[string]string{"bA": "zsh", "bC": "123"})
		wantNames(t, c, "zsh", "123", "editor", "files")
		for line, want := range map[string]string{
			"select-window -t zsh":  winA,
			"select-window -t zs":   winA,
			"select-window -t 123":  winB,
			"select-window -t =123": winB,
			"select-window -t 1":    winB,
			"select-window -t 12":   "can't find window: 12",
			"select-window -t fil":  winD,
		} {
			rec.calls = nil
			setWin(c, winD) // none of the targets but fil
			if line == "select-window -t fil" {
				setWin(c, winA)
			}
			before := c.win
			err := runCmd(c, SrcPrompt, line)
			got := ""
			switch {
			case err != nil:
				got = err.Error()
			case c.win != before:
				got = c.win // trex's window change (ownwin.go)
			}
			if got != want {
				t.Errorf("%s: %q (calls %v), want %q", line, got, rec.calls, want)
			}
		}
		rec.calls = nil
		if err := runCmd(c, SrcPrompt, "kill-pane -t 12"); err == nil || err.Error() != "can't find pane: 12" || len(rec.calls) != 0 {
			t.Errorf("kill-pane -t 12: %v, calls %v", err, rec.calls)
		}
	})
}

// The number keys select a window, or say there is none.
func TestPrefixDigitTargets(t *testing.T) {
	c, rec := testClient(t, "ctrl+b")
	press(c, "ctrl+b", "1")
	checkCalls(t, "prefix 1", selectedAsFocus(c, "w0", rec.calls), focusWin("w1"))
	rec.calls = nil
	press(c, "ctrl+b", "9")
	if len(rec.calls) != 0 || c.message != "can't find window: 9" {
		t.Errorf("prefix 9: calls %v, message %q", rec.calls, c.message)
	}
	// As tmux's :=N, a window named 7, with no window 7, is prefix 7.
	c, rec = testClient(t, "ctrl+b")
	c.view.Windows[1].Label = "7"
	press(c, "ctrl+b", "7")
	checkCalls(t, "prefix 7", selectedAsFocus(c, "w0", rec.calls), focusWin("w1"))
}
