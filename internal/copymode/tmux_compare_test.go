//go:build tmuxcompare

// The tmux comparison: runs copyCases, and random command sequences,
// through a real tmux and checks this package does the same. It generated
// the expectations in copyCases. It needs tmux 3.8 on PATH and never runs
// in the default make test:
//
//	go test -tags tmuxcompare -run TmuxCompare -timeout 30m ./internal/copymode
//
// tmux runs on a private socket (-L trex-compare-<pid>) with -f /dev/null,
// never the default server; the server is killed and its socket file
// removed after each run.

package copymode

import (
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// socketPath is where tmux puts the socket for -L name.
func socketPath(name string) string {
	dir := os.Getenv("TMUX_TMPDIR")
	if dir == "" {
		dir = "/tmp"
	}
	return filepath.Join(dir, fmt.Sprintf("tmux-%d", os.Getuid()), name)
}

// tmuxState is copy mode's state as tmux reports it, or exited, with the
// search match count it shows (-1 for none).
type tmuxState struct {
	want
	hsize int
	count int
}

// tmuxRun prints text into a w×h pane, enters copy mode (with -e if
// exitE), runs setup and then each command (a name, or "-N n name"), and
// returns the state after each, the first being the state on entry. It
// returns an error if tmux fails or hangs (tmux 3.8 can spin in panes of
// two or three rows).
func tmuxRun(t *testing.T, text string, w, h int, exitE bool, cmds []string) ([]tmuxState, error) {
	argvs := make([][]string, len(cmds))
	for i, c := range cmds {
		argvs[i] = strings.Fields(c)
	}
	return tmuxRunArgv(t, text, w, h, exitE, argvs)
}

// tmuxRunArgv is tmuxRun with each command given as the argv of a
// send-keys -X, so arguments may hold spaces.
func tmuxRunArgv(t *testing.T, text string, w, h int, exitE bool, cmds [][]string) ([]tmuxState, error) {
	t.Helper()
	sock := fmt.Sprintf("trex-compare-%d", os.Getpid())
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
		return strings.TrimSpace(string(out)), err
	}
	defer func() {
		if _, err := tmux("kill-server"); err != nil {
			// A hung server ignores kill-server. Match only this run's
			// server: its command line starts "tmux -L <sock> ".
			exec.Command("pkill", "-9", "-f", "^tmux -L "+sock+" ").Run()
		}
		os.Remove(socketPath(sock))
	}()
	if _, err := tmux("new-session", "-d", "-x", fmt.Sprint(w), "-y", fmt.Sprint(h), "cat "+f.Name()+"; exec sleep 1000",
		";", "set", "-g", "status", "off", ";", "set", "-g", "history-limit", "100000", ";", "set", "-g", "mode-keys", "vi"); err != nil {
		return nil, fmt.Errorf("new-session: %w", err)
	}
	time.Sleep(300 * time.Millisecond) // for cat
	enter := []string{"copy-mode"}
	if exitE {
		enter = append(enter, "-e")
	}
	if _, err := tmux(enter...); err != nil {
		return nil, fmt.Errorf("copy-mode: %w", err)
	}
	state := func() (tmuxState, error) {
		out, err := tmux("display", "-p", "#{pane_in_mode} #{copy_cursor_x} #{copy_cursor_y} #{scroll_position} #{history_size} #{?search_count,#{search_count},-1}")
		if err != nil {
			return tmuxState{}, err
		}
		var in int
		var s tmuxState
		if n, _ := fmt.Sscan(out, &in, &s.X, &s.Y, &s.OY, &s.hsize, &s.count); n < 1 || in == 0 {
			return tmuxState{want: want{Exit: true}}, nil
		}
		return s, nil
	}
	var states []tmuxState
	s, err := state()
	if err != nil {
		return nil, err
	}
	states = append(states, s)
	for _, c := range cmds {
		args := append([]string{"send-keys", "-X"}, c...)
		if _, err := tmux(args...); err != nil {
			return nil, fmt.Errorf("%v: %w", c, err)
		}
		if s, err = state(); err != nil {
			return nil, err
		}
		states = append(states, s)
	}
	return states, nil
}

// TestTmuxCompareCases checks copyCases against tmux, and prints a case
// line for each so the table can be regenerated.
func TestTmuxCompareCases(t *testing.T) {
	for _, tc := range copyCases {
		cmds := append([]string{}, tc.setup...)
		if tc.cmd != "" {
			cmds = append(cmds, fmt.Sprintf("-N %d %s", max(tc.n, 1), tc.cmd))
		}
		states, err := tmuxRun(t, tc.text, tc.w, tc.h, tc.exitE, cmds)
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		got := states[len(states)-1].want
		if got != tc.want {
			t.Errorf("%s: tmux %+v, table %+v", tc.name, got, tc.want)
		}
	}
}

// TestTmuxCompareRandom runs random command sequences through tmux and
// this package and reports the first difference in each. Panes have at
// least 4 rows: with fewer, tmux's scroll_to leaves the cursor below the
// view, which View deliberately doesn't (see View.scrollTo).
func TestTmuxCompareRandom(t *testing.T) {
	texts := []string{textA, textB, textC,
		"word\n\n\npara two line one\npara two line two\n\n   \nthird para\nwith/slashes/and.dots\n\nend\n",
		"$ ls -la /usr/local/bin\ntotal 42\ndrwxr-xr-x  2 root root 4096 Jan  1 00:00 .\n$ echo \"hello, world!\"\nhello, world!\n$ \n",
	}
	names := []string{"cursor-left", "cursor-right", "cursor-up", "cursor-down", "start-of-line", "end-of-line",
		"back-to-indentation", "next-word", "previous-word", "next-word-end", "next-space", "previous-space",
		"next-space-end", "top-line", "middle-line", "bottom-line", "history-top", "history-bottom", "page-up",
		"page-down", "halfpage-up", "halfpage-down", "scroll-up", "scroll-down", "scroll-middle",
		"previous-paragraph", "next-paragraph"}
	rng := rand.New(rand.NewPCG(1, 1))
	for ti, text := range texts {
		for trial := range 4 {
			w, h := []int{20, 10, 13}[trial%3], []int{4, 5, 6, 8}[trial]
			var cmds []string
			for range 60 {
				cmds = append(cmds, names[rng.IntN(len(names))])
			}
			states, err := tmuxRun(t, text, w, h, false, cmds)
			if err != nil {
				t.Errorf("text %d trial %d: %v", ti, trial, err)
				continue
			}
			v := start(text, w, h)
			for i, s := range states {
				if i > 0 {
					v.Do(cmds[i-1], 1)
				}
				oy, hsize := v.Position()
				got := tmuxState{want: want{X: v.cx, Y: v.cy, OY: oy}, hsize: hsize, count: s.count}
				if got != s {
					t.Errorf("text %d trial %d (%dx%d) step %d %v: tmux %+v, here %+v", ti, trial, w, h, i, cmds[:i], s, got)
					break
				}
			}
		}
	}
}

// TestTmuxCompareSearch checks searchCases against tmux and prints each
// case's states, so the table can be regenerated. It also runs random
// searches between motions on each case's text.
func TestTmuxCompareSearch(t *testing.T) {
	for _, tc := range searchCases {
		states, err := tmuxRunArgv(t, tc.text, tc.w, tc.h, false, tc.steps)
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		var got []string
		for _, s := range states[1:] {
			got = append(got, fmt.Sprintf("{%d, %d, %d, %d}", s.X, s.Y, s.OY, s.count))
		}
		fmt.Printf("%q: []searchState{%s},\n", tc.name, strings.Join(got, ", "))
		if tc.want == nil {
			continue
		}
		for i, s := range states[1:] {
			if w := (searchState{s.X, s.Y, s.OY, s.count}); w != tc.want[i] {
				t.Errorf("%s: step %d %v: tmux %+v, table %+v", tc.name, i, tc.steps[i], w, tc.want[i])
			}
		}
	}
}

// TestTmuxCompareSearchRandom runs random searches, repeats and motions
// through tmux and the searcher and reports the first difference in each.
func TestTmuxCompareSearchRandom(t *testing.T) {
	type text struct {
		s    string
		w, h int
		pats []string
	}
	texts := []text{
		{textS, 12, 6, []string{"foo", "Foo", "a", "a.c", "字", "e+", "l +$", "aa", "^b", "[ab]+", " "}},
		{textT, 10, 4, []string{"xy", "(xy)+", "y(xy)*", "x", "end", "z+"}},
		{textA, 10, 4, []string{"o", "[a-z]+", "abc", "字", "in", "e.x", "^ "}},
		{textB, 10, 6, []string{"l1", "x+", "l[0-9]+ x", "xxxx", "^l2", "0"}},
	}
	motions := []string{"cursor-down", "cursor-up", "next-word", "previous-word", "page-up", "page-down",
		"history-top", "history-bottom", "scroll-middle", "clear-selection", "start-of-line", "end-of-line"}
	rng := rand.New(rand.NewPCG(5, 5))
	for ti, tx := range texts {
		for trial := range 3 {
			var cmds [][]string
			for range 40 {
				switch r := rng.IntN(10); {
				case r < 3:
					cmd := []string{"search-forward", "search-backward", "search-forward-text", "search-backward-text"}[rng.IntN(4)]
					cmds = append(cmds, []string{cmd, tx.pats[rng.IntN(len(tx.pats))]})
				case r < 6:
					cmds = append(cmds, []string{[]string{"search-again", "search-reverse"}[rng.IntN(2)]})
				default:
					cmds = append(cmds, []string{motions[rng.IntN(len(motions))]})
				}
			}
			states, err := tmuxRunArgv(t, tx.s, tx.w, tx.h, false, cmds)
			if err != nil {
				t.Errorf("text %d trial %d: %v", ti, trial, err)
				continue
			}
			r := newSearcher(tx.s, tx.w, tx.h)
			for i, s := range states[1:] {
				if err := r.do(cmds[i]); err != nil {
					t.Errorf("text %d trial %d step %d %v: %v", ti, trial, i, cmds[i], err)
					break
				}
				if got, w := r.state(), (searchState{s.X, s.Y, s.OY, s.count}); got != w {
					t.Errorf("text %d trial %d step %d %v: tmux %+v, here %+v", ti, trial, i, cmds[:i+1], w, got)
					break
				}
			}
		}
	}
}

// tmuxSel prints text into a w×h pane, enters copy mode, runs cmds (each
// a name or "-N n name") and returns the selection state tmux reports:
// its formats, then what copy-selection-no-clear puts in a buffer.
func tmuxSel(t *testing.T, text string, w, h int, cmds []string) (selState, error) {
	t.Helper()
	sock := fmt.Sprintf("trex-compare-sel-%d", os.Getpid())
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
		return string(out), err
	}
	defer func() {
		if _, err := tmux("kill-server"); err != nil {
			exec.Command("pkill", "-9", "-f", "^tmux -L "+sock+" ").Run()
		}
		os.Remove(socketPath(sock))
	}()
	if _, err := tmux("new-session", "-d", "-x", fmt.Sprint(w), "-y", fmt.Sprint(h), "cat "+f.Name()+"; exec sleep 1000",
		";", "set", "-g", "status", "off", ";", "set", "-g", "history-limit", "100000", ";", "set", "-g", "mode-keys", "vi"); err != nil {
		return selState{}, fmt.Errorf("new-session: %w", err)
	}
	time.Sleep(300 * time.Millisecond) // for cat
	if _, err := tmux("copy-mode"); err != nil {
		return selState{}, err
	}
	for _, c := range cmds {
		if _, err := tmux(append([]string{"send-keys", "-X"}, strings.Fields(c)...)...); err != nil {
			return selState{}, fmt.Errorf("%s: %w", c, err)
		}
	}
	out, err := tmux("display", "-p", "#{pane_in_mode} #{copy_cursor_x} #{copy_cursor_y} #{scroll_position} #{rectangle_toggle} #{selection_active} #{selection_mode} [#{selection_start_x}] #{selection_start_x} #{selection_start_y} #{selection_end_x} #{selection_end_y}")
	if err != nil {
		return selState{}, err
	}
	var s selState
	var in, rect, active int
	var mode, has string
	fmt.Sscan(out, &in, &s.X, &s.Y, &s.OY, &rect, &active, &mode, &has, &s.SX, &s.SY, &s.EX, &s.EY)
	if in == 0 {
		return selState{Exit: true}, nil
	}
	s.Rect, s.Sel = rect == 1, has != "[]"
	if s.Sel {
		s.Active, s.Line = active == 1, mode == "line"
	} else {
		s.SX, s.SY, s.EX, s.EY = 0, 0, 0, 0
	}
	// Only what this copy copies: drop the buffers earlier copies made.
	for range 100 {
		if _, err := tmux("delete-buffer"); err != nil {
			break
		}
	}
	if _, err := tmux("send-keys", "-X", "copy-selection-no-clear"); err != nil {
		return selState{}, err
	}
	if buf, err := tmux("show-buffer"); err == nil {
		s.Copied, s.Text = true, buf
	}
	return s, nil
}

// TestTmuxCompareSelection checks selectionCases against tmux and prints
// each case's state, so the table can be regenerated.
func TestTmuxCompareSelection(t *testing.T) {
	for _, tc := range selectionCases {
		got, err := tmuxSel(t, tc.text, tc.w, tc.h, tc.cmds)
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		fmt.Printf("%q: %v,\n", tc.name, got)
		if got != tc.want {
			t.Errorf("%s:\ntmux  %v\ntable %v", tc.name, got, tc.want)
		}
	}
}

// TestTmuxCompareSelectionRandom runs random sequences of motions and
// selection commands through tmux and this package and compares the
// selection and the text copied.
func TestTmuxCompareSelectionRandom(t *testing.T) {
	texts := []struct {
		s    string
		w, h int
	}{{textD, 20, 8}, {textA, 10, 4}, {textB, 10, 6}, {textC, 12, 4}, {textD, 13, 5}}
	motions := []string{"cursor-left", "cursor-right", "cursor-up", "cursor-down", "start-of-line", "end-of-line",
		"next-word", "previous-word", "next-word-end", "top-line", "bottom-line", "history-top", "history-bottom",
		"page-up", "page-down", "halfpage-up", "halfpage-down", "scroll-up", "scroll-down", "scroll-middle",
		"previous-paragraph", "next-paragraph", "back-to-indentation"}
	sel := []string{"begin-selection", "select-line", "rectangle-toggle", "rectangle-on", "rectangle-off",
		"other-end", "clear-selection", "copy-selection", "copy-line", "copy-end-of-line", "-N 2 select-line", "-N 3 other-end"}
	rng := rand.New(rand.NewPCG(6, 6))
	for ti, tx := range texts {
		for trial := range 8 {
			var cmds []string
			for range 1 + rng.IntN(25) {
				if rng.IntN(3) == 0 {
					cmds = append(cmds, sel[rng.IntN(len(sel))])
				} else {
					cmds = append(cmds, motions[rng.IntN(len(motions))])
				}
			}
			want, err := tmuxSel(t, tx.s, tx.w, tx.h, cmds)
			if err != nil {
				t.Errorf("text %d trial %d: %v", ti, trial, err)
				continue
			}
			if got := runSel(t, tx.s, tx.w, tx.h, cmds); got != want {
				t.Errorf("text %d trial %d (%dx%d) %q:\ntmux %v\nhere %v", ti, trial, tx.w, tx.h, cmds, want, got)
			}
		}
	}
}
