package client

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	uv "github.com/charmbracelet/ultraviolet"

	"github.com/RESPRiT/trex/internal/command"
	"github.com/RESPRiT/trex/internal/rex"
)

// A model check of waiting lists (waitView), from a review: random
// lists of test commands, holds, releases, refusals, failing view
// fetches, drops, prefix : presses and prompt answers, checking after every step and at
// quiescence what waitView promises, and that the deadline is armed
// exactly while the head waits, for it.

type mcList struct {
	n        int
	ran      []int
	excused  bool
	outst    int
	failed   bool
	need     uint64
	prevVC   bool
	run      *listRun
	refused  bool
	template bool
	noView   bool // no command of it may change the view: it never waits its turn
	// typed is set for a line typed at prefix :, pinned if no list
	// waited when the prompt opened: its pane then holds until a
	// view-changing command of it has run (vcRan), else never.
	typed, pinned, vcRan bool
}

type mcState struct {
	lists []*mcList
	viol  []string
	c     *Client
}

var mc *mcState

func (s *mcState) v(f string, a ...any) { s.viol = append(s.viol, fmt.Sprintf(f, a...)) }

func mcExec(x *Ctx, a *command.Args, vc int, fail bool) error {
	if len(a.Positional) < 2 { // run bare, as TestViewCommandsUseGoView does
		for range vc {
			x.goView("session.focus_next_window", map[string]any{"session_id": "sess", "wrap": true})
		}
		return nil
	}
	L, _ := strconv.Atoi(a.Positional[0])
	I, _ := strconv.Atoi(a.Positional[1])
	s := mc
	ml := s.lists[L]
	if slices.Contains(ml.ran, I) {
		s.v("list %d cmd %d ran twice", L, I)
	}
	if len(ml.ran) > 0 && ml.ran[len(ml.ran)-1] != I-1 || len(ml.ran) == 0 && I != 0 {
		s.v("list %d cmd %d ran after %v", L, I, ml.ran)
	}
	if I == 0 && !ml.noView {
		ml.run = x.run
		for _, r := range s.c.lists {
			for K, o := range s.lists {
				if o.run == r && K < L && !o.template && !ml.template {
					s.v("list %d started while earlier list %d still in c.lists", L, K)
				}
			}
		}
		for K := 0; K < L; K++ {
			if !ml.template && !s.lists[K].template && !s.lists[K].refused && len(s.lists[K].ran) == 0 && !s.lists[K].excused {
				s.v("list %d started before earlier list %d", L, K)
			}
		}
	}
	if I > 0 && ml.prevVC {
		if ml.outst > 0 || ml.failed || s.c.view.Revision < ml.need {
			s.v("list %d cmd %d ran: outst %d failed %v view %d need %d", L, I, ml.outst, ml.failed, s.c.view.Revision, ml.need)
		}
	}
	if ml.typed {
		if pin := ml.pinned && !ml.vcRan; (x.pane != "") != pin || x.untilView != pin {
			s.v("typed list %d cmd %d: pane %q untilView %v, want pinned %v", L, I, x.pane, x.untilView, pin)
		}
		ml.vcRan = ml.vcRan || vc > 0
	}
	ml.ran = append(ml.ran, I)
	ml.outst, ml.failed, ml.need, ml.prevVC = 0, false, 0, vc > 0
	if fail {
		ml.excused = true
		return fmt.Errorf("probe fail")
	}
	for range vc {
		ml.outst++
		x.goViewThen("session.focus_next_window", map[string]any{"session_id": "sess", "wrap": true}, func(res json.RawMessage, err error) {
			if len(ml.ran) == 0 || ml.ran[len(ml.ran)-1] != I {
				return // a later command's
			}
			ml.outst--
			if err != nil {
				ml.failed, ml.excused = true, true
				return
			}
			var r struct{ Revision uint64 }
			json.Unmarshal(res, &r)
			ml.need = max(ml.need, r.Revision)
		})
	}
	return nil
}

func init() {
	commands.Register(command.Spec{Name: "pvc", MaxArgs: 2, ViewChanging: true}, func(x *Ctx, a *command.Args) error { return mcExec(x, a, 1, false) })
	commands.Register(command.Spec{Name: "pvc2", MaxArgs: 2, ViewChanging: true}, func(x *Ctx, a *command.Args) error { return mcExec(x, a, 2, false) })
	commands.Register(command.Spec{Name: "pmark", MinArgs: 2, MaxArgs: 2}, func(x *Ctx, a *command.Args) error { return mcExec(x, a, 0, false) })
	commands.Register(command.Spec{Name: "pfail", MinArgs: 2, MaxArgs: 2}, func(x *Ctx, a *command.Args) error { return mcExec(x, a, 0, true) })
}

func TestListsModel(t *testing.T) {
	// The deadline is tested on its own (TestListDeadline): here no wait
	// is cut short, so every list not excused must run to its end.
	old := listWait
	listWait = 24 * time.Hour
	defer func() { listWait = old }()
	for seed := int64(0); seed < 300; seed++ {
		synctest.Test(t, func(t *testing.T) {
			rng := rand.New(rand.NewSource(seed))
			c, f, l := loopClient(t, paneCalls, withWindow("w2", "b9", "me"))
			f.setPlan(dialStep{})
			l.t = nil
			startLoop(t, c)
			synctest.Wait()
			s := &mcState{c: c}
			mc = s
			var log []string
			holding, viewErr := false, false
			excuseAll := func() { // on the loop, which reads the lists
				onLoop(t, c, func() {
					for _, ml := range s.lists {
						ml.excused = true
					}
				})
			}
			for op := 0; op < 30; op++ {
				switch k := rng.Intn(10); {
				case k < 4:
					L := len(s.lists)
					n := 1 + rng.Intn(4)
					ml := &mcList{n: n, excused: viewErr}
					pending := []*mcList{ml} // added on the loop, which reads s.lists
					var parts []string
					for i := range n {
						name := []string{"pvc", "pvc", "pvc2", "pmark", "pmark", "pfail"}[rng.Intn(6)]
						if rng.Intn(10) < 1 {
							name = "pfail"
						} else if name == "pfail" {
							name = "pvc"
						}
						p := fmt.Sprintf("%s %d %d", name, L, i)
						switch rng.Intn(8) {
						case 0:
							p = fmt.Sprintf("if -F 1 '%s'", p)
						case 1:
							M := L + len(pending)
							tn := 1 + rng.Intn(2)
							tl := &mcList{n: tn, template: true, excused: true}
							pending = append(pending, tl)
							var tp []string
							for j := range tn {
								tp = append(tp, fmt.Sprintf("%s %d %d", []string{"pvc", "pmark"}[rng.Intn(2)], M, j))
							}
							p = fmt.Sprintf("command-prompt \"%s\" ; %s", strings.Join(tp, " ; "), p)
						}
						parts = append(parts, p)
					}
					src := SrcKey
					if rng.Intn(4) == 0 {
						src = SrcConfig
					}
					line := strings.Join(parts, " ; ")
					if strings.Contains(line, "command-prompt") {
						ml.template = true // exempt from order checks
					}
					ml.noView = !strings.Contains(line, "pvc") && !strings.Contains(line, "if ") && !strings.Contains(line, "command-prompt")
					single := n == 1 && !strings.Contains(line, "if ") && !strings.Contains(line, "command-prompt")
					log = append(log, "start "+line)
					onLoop(t, c, func() {
						s.lists = append(s.lists, pending...)
						idle := len(c.lists) == 0
						defer func() {
							if single && idle && len(c.lists) != 0 {
								s.v("single command %q left %d lists waiting", line, len(c.lists))
							}
						}()
						l, err := commands.Parse(line)
						if err != nil {
							t.Errorf("parse %q: %v", line, err)
							return
						}
						x := c.newCtx(src)
						x.onErr = func(err error) {
							if err == errListsFull { // the rest after a prompt, refused at the bound
								ml.excused = true
							}
							c.flashErr(err)
						}
						if err := c.runList(x, l); err != nil {
							if err == errListsFull {
								ml.refused = true
							}
							ml.excused = true
						}
					})
				case k == 4:
					log = append(log, "hold")
					hold(l, "session.focus_next_window")
					holding = true
				case k == 5:
					log = append(log, "releaseOne")
					l.mu.Lock()
					n := len(l.held)
					l.mu.Unlock()
					if n > 0 {
						l.releaseOne()
					}
				case k == 6:
					log = append(log, "releaseAll")
					l.releaseHeld()
					holding = false
				case k == 7:
					if rng.Intn(3) == 0 {
						log = append(log, "refuse")
						l.refuseHeld(&rex.APIError{Code: "conflict", Message: "no"})
						holding = false
					} else {
						viewErr = !viewErr
						log = append(log, fmt.Sprintf("viewErr %v", viewErr))
						if viewErr {
							setErr(l, "session.view", errViewTimeout)
							excuseAll()
						} else {
							setErr(l, "session.view", nil)
						}
					}
				case k == 8:
					if rng.Intn(3) == 0 {
						log = append(log, "drop")
						f.setPlan(dialStep{}, dialStep{forget: rng.Intn(2) == 0})
						excuseAll()
						l.drop()
						settle(2 * time.Second)
						l = f.newest()
						l.mu.Lock()
						l.t = nil
						l.mu.Unlock()
						holding, viewErr = false, false
					} else {
						log = append(log, "settle")
						settle(time.Duration(rng.Intn(20)) * time.Second)
					}
				default:
					switch rng.Intn(4) {
					case 3:
						// prefix :, then a line, through input: the prompt
						// opens in the same turn, lists waiting or not.
						M, tn := len(s.lists), 1+rng.Intn(3)
						var tp []string
						for j := range tn {
							tp = append(tp, fmt.Sprintf("%s %d %d", []string{"pvc", "pvc2", "pmark"}[rng.Intn(3)], M, j))
						}
						line := strings.Join(tp, " ; ")
						log = append(log, "prefix : "+line)
						onLoop(t, c, func() {
							if c.overlay != nil {
								return
							}
							s.lists = append(s.lists, &mcList{n: tn, template: true, excused: true, typed: true, pinned: len(c.lists) == 0})
							c.handleInput(uv.KeyPressEvent(key("ctrl+b")))
							c.handleInput(uv.KeyPressEvent(key(":")))
							if _, ok := c.overlay.(*Prompt); !ok {
								s.v("op %d: prefix : opened no prompt (%d lists waiting)", op, len(c.lists))
								return
							}
							typeText(c, line)
						})
					case 0:
						log = append(log, "Enter")
						send(t, c, "Enter")
					case 1:
						log = append(log, "Escape")
						send(t, c, "Escape")
					default:
						b := rng.Intn(2) == 0
						log = append(log, fmt.Sprintf("noRev %v", b))
						l.mu.Lock()
						l.noRevision["session.focus_next_window"] = b
						l.mu.Unlock()
					}
				}
				onLoop(t, c, func() {
					if len(c.lists) > maxLists {
						s.v("lists %d > max", len(c.lists))
					}
					// The deadline (armListWait): armed iff the head waits,
					// for that head and its command; no other list waits.
					headW := len(c.lists) > 0 && c.lists[0].waiting
					armed := c.listTimer.t != nil && !c.listTimer.t.stopped
					if headW != armed {
						s.v("op %d: head waiting %v, deadline armed %v", op, headW, armed)
					}
					if h := c.lists; headW && armed && (c.listTimer.r != h[0] || c.listTimer.cmd != h[0].cmd) {
						s.v("op %d: deadline for %p/%d, head %p/%d", op, c.listTimer.r, c.listTimer.cmd, h[0], h[0].cmd)
					}
					for i, r := range c.lists[min(1, len(c.lists)):] {
						if r.waiting {
							s.v("op %d: list %d waiting behind the head", op, i+1)
						}
					}
				})
				_ = holding
				// no list waiting with calls == 0 and not resolvable
			}
			// quiesce
			setErr(l, "session.view", nil)
			for range 6 {
				send(t, c, "Escape")
				l.releaseHeld()
				settle(time.Minute)
				f.touch()
				settle(time.Minute)
			}
			onLoop(t, c, func() {
				if len(c.lists) != 0 {
					s.v("quiescent: %d lists left (head waiting %v calls %d rev %d view %d fetchSeq %d viewSeq %d)", len(c.lists), c.lists[0].waiting, c.lists[0].calls, c.lists[0].rev, c.view.Revision, c.lists[0].fetchSeq, c.viewSeq)
				}
				if len(c.lists) > maxLists {
					s.v("lists %d > max", len(c.lists))
				}
			})
			onLoop(t, c, func() {
				for L, ml := range s.lists {
					if !ml.excused && len(ml.ran) != ml.n {
						s.v("list %d ran %v of %d, not excused", L, ml.ran, ml.n)
					}
				}
			})
			if len(s.viol) > 0 {
				t.Errorf("seed %d: %v\nops: %s", seed, s.viol, strings.Join(log, " | "))
			}
		})
	}
}
