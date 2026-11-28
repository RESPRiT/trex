//go:build tmuxcompare

// The tmux comparison's mouse cases: gestures sent to a real tmux 3.8
// client through a pty (testdata/tmuxpty.py, needing python3), with tmux's
// default mouse bindings and mode-keys vi, against what this package does
// for the same gestures as trex's bindings run them. Auto-scroll is left
// out: it is timed, and differs from tmux on purpose (see drag.go), so no
// drag here touches the pane's top or bottom row. Run with the rest:
//	go test -tags tmuxcompare -run TmuxCompareMouse -timeout 10m ./internal/copymode
// tmux runs on a private socket (-L trex-compare-mouse-<pid>) with -f
// /dev/null, never the default server, and is killed after each case.

package copymode

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// mouseEv is a mouse event at a pane cell (0-based), or with kind "copy"
// a copy-selection-no-clear.
type mouseEv struct {
	kind string // press, drag, release, wheelup, wheeldown, copy
	x, y int
}

func (e mouseEv) sgr() string {
	switch e.kind {
	case "press":
		return fmt.Sprintf(`\x1b[<0;%d;%dM`, e.x+1, e.y+1)
	case "drag":
		return fmt.Sprintf(`\x1b[<32;%d;%dM`, e.x+1, e.y+1)
	case "release":
		return fmt.Sprintf(`\x1b[<0;%d;%dm`, e.x+1, e.y+1)
	case "wheelup":
		return fmt.Sprintf(`\x1b[<64;%d;%dM`, e.x+1, e.y+1)
	case "wheeldown":
		return fmt.Sprintf(`\x1b[<65;%d;%dM`, e.x+1, e.y+1)
	}
	return ""
}

type mouseCase struct {
	name string
	text string // "" for numbered(40)
	// setup are tmux commands run first (copy-mode, send -X ..., unbind
	// ...); unbound says MouseDragEnd1Pane was unbound.
	setup   [][]string
	unbound bool
	events  []mouseEv
}

func ev(kind string, x, y int) mouseEv { return mouseEv{kind, x, y} }

const wideText = "a\nb\n漢漢漢\nxyz\n"

var mouseCases = []mouseCase{
	// Along the bottom and top rows of a scrolled pane: only what is
	// dragged over (no motion here arms tmux's timer).
	{name: "along the bottom row, scrolled", events: []mouseEv{
		ev("wheelup", 3, 3), ev("wheelup", 3, 3), ev("press", 0, 7), ev("drag", 1, 7), ev("drag", 2, 7), ev("release", 2, 7)}},
	{name: "along the top row, scrolled", events: []mouseEv{
		ev("wheelup", 3, 3), ev("wheelup", 3, 3), ev("press", 0, 0), ev("drag", 1, 0), ev("drag", 2, 0), ev("release", 2, 0)}},
	// Presses and releases on a wide character's right half.
	{name: "wide: press on a right half, drag right", text: wideText, events: []mouseEv{
		ev("press", 1, 2), ev("drag", 3, 2), ev("release", 3, 2)}},
	{name: "wide: back to the right half", text: wideText, events: []mouseEv{
		ev("press", 1, 2), ev("drag", 2, 2), ev("drag", 1, 2), ev("release", 1, 2)}},
	{name: "wide: release on a right half", text: wideText, events: []mouseEv{
		ev("press", 0, 3), ev("drag", 2, 3), ev("drag", 3, 2), ev("release", 3, 2)}},
	{name: "wide: press and release on a right half", text: wideText, events: []mouseEv{
		ev("press", 3, 2), ev("drag", 4, 2), ev("drag", 3, 2), ev("release", 3, 2)}},
	{name: "drag down from the shell", events: []mouseEv{
		ev("press", 1, 2), ev("drag", 2, 2), ev("drag", 2, 4), ev("drag", 0, 5), ev("release", 0, 5)}},
	{name: "drag up from the shell", events: []mouseEv{
		ev("press", 2, 5), ev("drag", 1, 3), ev("drag", 0, 2), ev("release", 0, 2)}},
	{name: "drag back to the press", events: []mouseEv{
		ev("press", 1, 3), ev("drag", 2, 3), ev("drag", 1, 3), ev("release", 1, 3)}},
	{name: "drag past the line's end", events: []mouseEv{
		ev("press", 0, 2), ev("drag", 9, 2), ev("drag", 12, 4), ev("release", 12, 4)}},
	{name: "wheel", events: []mouseEv{
		ev("wheelup", 3, 3), ev("wheelup", 3, 3), ev("wheelup", 3, 3), ev("wheeldown", 3, 3), ev("wheeldown", 3, 3), ev("wheeldown", 3, 3)}},
	{name: "wheel then drag", events: []mouseEv{
		ev("wheelup", 3, 3), ev("wheelup", 3, 3), ev("press", 1, 2), ev("drag", 1, 3), ev("drag", 2, 4), ev("release", 2, 4)}},
	{name: "keyboard copy mode, drag", setup: [][]string{{"copy-mode"}, {"send", "-X", "cursor-up"}}, events: []mouseEv{
		ev("press", 1, 2), ev("drag", 1, 3), ev("release", 1, 3), ev("wheeldown", 3, 3)}},
	{name: "grab the end", setup: [][]string{{"copy-mode"}, {"unbind", "-T", "copy-mode-vi", "MouseDragEnd1Pane"}}, unbound: true, events: []mouseEv{
		ev("press", 1, 2), ev("drag", 1, 4), ev("release", 1, 4),
		ev("press", 1, 4), ev("drag", 2, 5), ev("release", 2, 5), ev("copy", 0, 0)}},
	{name: "grab the start", setup: [][]string{{"copy-mode"}, {"unbind", "-T", "copy-mode-vi", "MouseDragEnd1Pane"}}, unbound: true, events: []mouseEv{
		ev("press", 1, 2), ev("drag", 1, 5), ev("release", 1, 5),
		ev("press", 1, 3), ev("drag", 0, 1), ev("release", 0, 1), ev("copy", 0, 0)}},
	{name: "press off the selection", setup: [][]string{{"copy-mode"}, {"unbind", "-T", "copy-mode-vi", "MouseDragEnd1Pane"}}, unbound: true, events: []mouseEv{
		ev("press", 1, 2), ev("drag", 1, 3), ev("release", 1, 3),
		ev("press", 0, 5), ev("drag", 1, 6), ev("release", 1, 6), ev("copy", 0, 0)}},
}

// mouseState is copy mode's state after an event, as tmux reports it.
type mouseState struct {
	In          bool
	X, Y, OY    int
	Buffer      string // after the last event: the newest paste buffer
	BufferValid bool
}

func tmuxMouseRun(t *testing.T, text string, w, h int, tc mouseCase) ([]mouseState, error) {
	t.Helper()
	sock := fmt.Sprintf("trex-compare-mouse-%d", os.Getpid())
	f, err := os.CreateTemp("", "trex-compare")
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(f.Name())
	f.WriteString(text)
	f.Close()
	tmux := func(args ...string) (string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "tmux", append([]string{"-L", sock, "-f", "/dev/null"}, args...)...)
		cmd.Env = append(os.Environ(), "LANG=en_US.UTF-8", "LC_ALL=en_US.UTF-8")
		cmd.WaitDelay = time.Second
		out, err := cmd.Output()
		return strings.TrimRight(string(out), "\n"), err
	}
	defer func() {
		if _, err := tmux("kill-server"); err != nil {
			exec.Command("pkill", "-9", "-f", "^tmux -L "+sock+" ").Run()
		}
		os.Remove(socketPath(sock))
	}()
	if _, err := tmux("new-session", "-d", "-x", fmt.Sprint(w), "-y", fmt.Sprint(h), "cat "+f.Name()+"; exec sleep 1000",
		";", "set", "-g", "status", "off", ";", "set", "-g", "mode-keys", "vi", ";", "set", "-g", "mouse", "on"); err != nil {
		return nil, fmt.Errorf("new-session: %w", err)
	}
	time.Sleep(300 * time.Millisecond) // for cat
	for _, s := range tc.setup {
		if _, err := tmux(s...); err != nil {
			return nil, fmt.Errorf("%v: %w", s, err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	client := exec.CommandContext(ctx, "python3", "-I", "testdata/tmuxpty.py", fmt.Sprint(w), fmt.Sprint(h),
		"tmux", "-L", sock, "-f", "/dev/null", "attach")
	client.WaitDelay = time.Second
	in, err := client.StdinPipe()
	if err != nil {
		return nil, err
	}
	outPipe, err := client.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := client.Start(); err != nil {
		return nil, err
	}
	defer client.Wait()
	defer in.Close()
	out := bufio.NewScanner(outPipe)
	ack := func() error {
		if !out.Scan() {
			return fmt.Errorf("the pty client ended: %v", out.Err())
		}
		return nil
	}
	if err := ack(); err != nil {
		return nil, err
	}
	var states []mouseState
	for _, e := range tc.events {
		if e.kind == "copy" {
			if _, err := tmux("send", "-X", "copy-selection-no-clear"); err != nil {
				return nil, err
			}
		} else {
			if _, err := io.WriteString(in, e.sgr()+"\n"); err != nil {
				return nil, err
			}
			if err := ack(); err != nil {
				return nil, err
			}
		}
		o, err := tmux("display", "-p", "#{pane_in_mode} #{copy_cursor_x} #{copy_cursor_y} #{scroll_position}")
		if err != nil {
			return nil, err
		}
		var s mouseState
		var inMode int
		fmt.Sscan(o, &inMode, &s.X, &s.Y, &s.OY)
		if s.In = inMode != 0; !s.In {
			s = mouseState{}
		}
		states = append(states, s)
	}
	if b, err := tmux("show-buffer"); err == nil {
		states[len(states)-1].Buffer, states[len(states)-1].BufferValid = b, true
	}
	return states, nil
}

// replayMouse is what this package does for tc's events, as trex's
// default bindings run it: the state after each event, and what the last
// copy copied.
func replayMouse(text string, w, h int, tc mouseCase) []mouseState {
	var v *View
	enter := func() { v = start(text, w, h) }
	for _, s := range tc.setup {
		switch {
		case s[0] == "copy-mode":
			enter()
		case s[0] == "send":
			v.Do(s[len(s)-1], 1)
		}
	}
	var states []mouseState
	var buffer string
	var buffered, dragging bool
	var press mouseEv
	copyNow := func(cancel bool) {
		r, _ := v.Do(map[bool]string{true: "copy-pipe-and-cancel", false: "copy-selection-no-clear"}[cancel], 1)
		if r.Text != nil {
			buffer, buffered = string(r.Text), true
		}
		if r.Exit {
			v = nil
		}
	}
	for _, e := range tc.events {
		switch e.kind {
		case "press":
			press, dragging = e, false
		case "drag":
			switch {
			case dragging:
				v.DragTo(e.x, e.y)
			case v == nil: // copy-mode -M
				enter()
				v.StartDrag(press.x, press.y, e.x, e.y)
				dragging = true
			default: // select-pane; send -X begin-selection
				v.PointerTo(e.x, e.y)
				v.StartDrag(press.x, press.y, e.x, e.y)
				dragging = true
			}
		case "release":
			if dragging && v != nil {
				v.EndDrag()
				if !tc.unbound {
					v.PointerTo(e.x, e.y)
					copyNow(true)
				}
			}
			dragging = false
		case "wheelup":
			if v == nil {
				enter()
				v.ExitAtBottom = true
			} else {
				v.Do("scroll-up", 5)
			}
		case "wheeldown":
			if v != nil {
				if r, _ := v.Do("scroll-down", 5); r.Exit {
					v = nil
				}
			}
		case "copy":
			copyNow(false)
		}
		var s mouseState
		if v != nil {
			oy, _ := v.Position()
			s = mouseState{In: true, X: v.cx, Y: v.cy, OY: oy}
		}
		states = append(states, s)
	}
	states[len(states)-1].Buffer, states[len(states)-1].BufferValid = buffer, buffered
	return states
}

func TestTmuxCompareMouse(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("needs python3 for the pty client")
	}
	w, h := 20, 8
	for _, tc := range mouseCases {
		text := tc.text
		if text == "" {
			text = numbered(40)
		}
		want, err := tmuxMouseRun(t, text, w, h, tc)
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		t.Logf("%s: tmux %+v", tc.name, want)
		got := replayMouse(text, w, h, tc)
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("%s: after %v: tmux %+v, here %+v", tc.name, tc.events[:i+1], want[i], got[i])
				break
			}
		}
	}
}
