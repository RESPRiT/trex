# Untested edge cases

Edge cases deliberately left untested, grouped by package or feature, each with why it wasn't tested.

## Borders and resizing (internal/layout, setSplitRatio)

- setSplitRatio and shiftSplit driven from trex against a live server: only a probe copy of the one-call-out logic and the layout helpers were run live; the client code ran against the fake server.
- A corner drag's lines when the outer line's call is refused: the fake refuses only malformed calls, and a refusal of one line of a set needs a server-side conflict to provoke.
- A floating layer's split dragged in a layer too small to divide it: Compute draws no line there, so nothing is dragged; tried live only on a split that fits.
- Views without split IDs on a real server: current servers always send split_id (API revision 24); only the fake and unit tests cover the fallback by blocks.
- tmux's re-picking of the dragged lines at every motion: not emulated; the set is fixed at the press (FindBorders), so only the first motion matches tmux exactly.
- Pane sizes held during a drag (sizesHeld) while a take or a new pane also comes in: they wait for the drag's end with the rest; only the fuzz mixes them.
- A burst of resizes from the outer terminal being resized (or a held `resize-pane` key): each step still resizes the panes' terminals, so zsh can garble its prompt as a float drag did; not held, not tested live.
- A terminal.resize refused while a newer size waits: the newer one is sent on the refusal too; covered only by the fuzz (sizefuzz_test.go), which refuses at random.
- A terminal.resize refused with no newer size waiting: trex keeps believing the refused size (sizes), as on main, until the pane's size next changes; the fuzz tolerates it.
- A key typed right after a drag's release reaches the program before its final size: the calls go resize_layer (or resize_pane), client.key, then terminal.resize once the view comes.
- A drag in progress when trex's own terminal is resized: the drag ends there (its area changed), the rest of the gesture inert; seen only in the fuzz.
- A lost release during a gesture that holds nothing (a copy-mode selection, a drag already dropped) with a terminal that doesn't report every motion: a key doesn't end it (keys work during a selection); the next press or focus out does, as before.
- A key that is a modifier alone (kitty keyboard protocol) during a drag: it doesn't end the gesture; only the code path is covered, by no test.
- An unanswered terminal.resize on a live connection: that pane's later sizes wait behind it (one call out a block) until the connection is replaced; the fake always answers.

## Joining panes

- `join-pane` into a zoomed window from a pane that wasn't its window's focused one (the server keeps the zoom and the moved pane is hidden behind it, probed live): the fake mirrors it, but no test asserts it, as trex only shows the server's view.
- The server refusing a move (`conflict` when the destination window is full, `not_found` for a pane closed between the view and the call): shown by the shared refusal path, which other commands' tests cover.
- `join-pane -s =` or `-t =` from a mouse binding: no default binding runs it, and the mouse target is the same `PaneArg` path `select-pane -t =` tests.
- `join-pane` from a prompt whose pane has closed since it opened: the shared `errCtxPaneClosed` path, tested for other commands.
- A source or destination that turns floating between the view and the call: the server would move it; too narrow a race to stage on the fake.

## Border drag

- An overlay or a session change ending a border drag mid-gesture: only the window, zoom and split-gone ends are tested; the overlay and session checks are the same liveness test (borderDragLive), reached from setOverlay and applyView.
- A border drag over views without split IDs (the BorderBetween fallback in borderDragLive): current servers always send split_id.
- A window switch, zoom or close of the dragged split mid-drag on a live server: covered by unit tests only; live runs dragged column, junction, edge and click cases.
- Four panes side by side, an inner border dragged to its limit: the last pane is hidden until dragged back (Compute divides inner splits by ratio, not by their minimums; see the TODO at minExtent).
- `resize-pane -M` from the prompt (`prefix :`): no mouse event, so it does nothing like any other non-mouse run, but no test opens the prompt for it.
- Rebinding `MouseDrag1Border` to another command, or `resize-pane -M` to another mouse key: only the default binding is tested.

## Status line

- `status-position` or `status` changed during a mouse drag: the gesture's owner keeps its last rect (mouseLayoutChanged), not checked with the row moving under it.
- A one-row terminal with `status-position top` or `status off`: help, the prompt and a message share the only row; not a default terminal size.
- `#{client_tty}` on Linux (/proc/self/fd/0) and from a terminal whose device isn't under /dev or /dev/pts: only the macOS /dev scan was run live.
- `#{m:...}` with an unclosed `[` is refused: tmux on macOS gives 0, tmux on glibc was not measured.
- `#{m/r:...}` uses Go's regexp, not POSIX ERE: patterns where the two differ (back-references, collating elements) are not compared with tmux.
- fnmatch's `[^]a]` and the punct and xdigit classes: not compared with tmux.
- An escape on the top of an fnmatch range (`[a-\z]`): not compared with tmux.
- `opts.tty` set by attach on a real terminal: only the live status-row check covers it, no unit test.
- Truthiness at the top level of `if -F` ("01" is false, as before) against inside `#{?...}` ("01" true, measured): the top-level rule wasn't measured against tmux.
- A status-style format whose result changes between frames because of a variable other than a user option or pane_in_mode (alternate_on, mouse_any_flag): re-evaluation is per frame, but only those two are tested.
- A border style set from a config file to a literal value trex can't take: reported through the same skip path as status-style's, tested only at the prompt for the borders.
- A formatted border style reading pane_in_mode: expanded for the focused pane as status-style is (tested there), not for the borders.
- A floating layer's label under a border style with attributes (reverse, underscore, hidden): it takes the box's style whole; not checked.
- Re-setting a border style to a different bad literal value that fails with the same message: reported again (force), as status-style's path is; not tested for the borders.
- Two style options failing in the same frame from the prompt: both reach show-messages, but the second flash replaces the first; not tested.
- A floating layer's inner borders under a formatted style: they take the same per-frame styles as its box, which is tested; the inner borders aren't checked cell by cell.
- The Z flag on a window zoomed through a floating pane (zoomed_block_id alone, no tiled zoom): covered by the float-zoom golden and TestStatusZoomed, not checked live against Rex.
- The space for a flagless window compared with tmux 3.8 only with ASCII names.

## Resizing and swapping panes (resize-pane, swap-pane)

- resize-pane in a split already too small for both sides' minimums: the window has to be shrunk below them first; RatioFor's widening is pinned by the layout tests.
- resize-pane -t on a pane of a window other than the current one: the layout is computed in the current window's area, as that window would be drawn; the fake checks no area.
- resize-pane or swap-pane when the window's focused pane is floating and the layout is zoomed (TODO in resizeTiled): the unzoom names the window, whose floating zoom the server would toggle instead; needs a captured view with both zooms.
- swap-pane's focus in a window that is neither current nor holds the focused pane: tmux sets that window's active pane without switching; trex leaves it to the server, and the fake models only the probed cases.
- swap-pane -Z -d: the server ends a layout's zoom when focus moves to another of its panes; the fake doesn't model that, and it was checked only against the reference.
- The kitty protocol's repeat and release forms of ctrl/alt+arrow (CSI 1;5:2C, CSI 1;3:3D): event types are #37's (skipped); only the legacy and press (:1) forms were fed.

## Moving windows

- A window opened or closed by another client between the view and a `move-window` or `swap-window` call: the IDs sent stay valid or are refused (`not_found`), the shared refusal path; too narrow a race to stage on the fake.
- `move-window -s =` or `-t =` from a status-line click: no default binding runs it, and the mouse target is the same `WindowArg` path `select-window -t =` tests (only the no-mouse error is tested).
- `swap-window`'s first call refused: nothing more is sent, by the same `then` check as the second's; only the second's refusal is tested.
- `move-window` from a prompt whose pane has closed since it opened: the shared `errCtxPaneClosed` path, tested for other commands.
- An empty answer at `prefix .` does nothing (tmux moves the window to the end): not tested as a difference, left as the prompt's general rule.

## Floating panes

- A focus answer overtaken by another client's change before trex's next view: the raise decision is made on whichever view comes first at that revision; not tested because it needs two clients racing.
- Rex.app and trex both raising layers at once: not tested; the server orders the calls.
- More floating layers than the cascade has room for: `new-pane` starts again at the top-left; compared with tmux 3.8 for two floats only.
- `move-pane -z N` past the number of floating layers: clamped to the back; not compared with tmux.
- `resize-pane` or `move-pane` on a minimized layer's pane (reached by a `.N` target): sends the new bounds; not tried live.
- A window whose layout another client emptied (all its panes floating; trex refuses to float the last tiled pane): `join-pane` refuses with "no tiled pane to join"; not tried live.
- A float Rex.app placed off the cell grid (pixel bounds), then moved by keys: trex starts from the cells it draws; not tried with Rex.app.
- `switch-client -T` while a repeatable binding is repeating: ends the repeat first; not tested.
- A zoomed float moved by `prefix g`: the zoom covers the window, so the move shows only once unzoomed; not tried.
- `prefix *` on a zoomed window: Rex keeps a tiled zoom behind the new float, a float zoom ends; not tried live.
- `move-pane -z` past the number of floats in a live window: clamped to the back, as unit-tested; not tried live.
- `switch-client -T copy-mode-vi` (a mode's table as the key table): the next key runs a copy-mode command outside the mode; not tried.
- A floating pane dragged while another client moves or resizes the same layer: the newest box of each wins at the server; not tried.
- `new-pane -M` when the new layer's answer comes after the release: the release's box is kept and sent once the layer is known; only the fake's immediate answer is tested.
- Alt-drag on a floating pane whose program reports the mouse: the program gets the press and the release (measured from where the pane was at the press), not the drag; not tried live.
- A floating pane's split dragged while its layer is moved or resized by keys: the split's lines are re-found in the layer's layout each motion; not tested.
- A box control clicked in the frame after its box moved (another client's view arriving between frame and click): the hit uses the controls the last frame drew against the newest layout; not tested.
- tmux's box controls under a status line wrapped to the box's bottom edge with the box at the window's last row: measured only with the box inside the window.
- `[t]` on a float whose window has no tiled pane left (another client floated them all): join-pane's refusal shows; not tried live.
- The `[x]` prompt answered after another client closed or moved the pane: confirm-before's own handling (the pane it opened on); not tested for the control.

## window-size

- A pane drawn at another client's size, larger than this client's area, under `manual`: only the claims are tested (the fake server); how such a pane is drawn is checked by eye in a live run only (a smaller one is the outside area's, below).

## Outside area

- Rex.app as the client that sized the window: its panes are laid out in pixels, so their sizes may not add up to a window (TODO at layout.Extent); only trex clients were tried.
- A pane the sizing client hides (a split with no room for both sides) keeps an old size, which Extent adds in all the same; not staged.
- The panes owned by two different other clients at once: Extent adds them up as one window; not tested.
- A floating pane's zoom with an outside area: the outer border stays in the inactive style (no tiled pane is focused); not compared with tmux.
- `status-position top` with an outside area: the window starts on row 1 as the pane area does; only the bottom status line is tested.
- A take that times out (claimTimeout) without the view answering: the outside area stays (it ends only when the view says the panes are trex's); only a refused take is tested.
- A pending take answered by a third client taking the panes: the outside area takes the third client's size from the mirrors; not staged.
- claim given trex's full-size layout rather than the drawn one: a pane hidden at the other client's size can't be staged (Extent leaves room for every pane), so no test tells the two apart.
- A floating pane's zoom in Extent (its size is the window's): only a tiled zoom is tested.
- A border drag whose layout switches from the other client's size to trex's mid-gesture (the view saying the panes are trex's): the lines are found again by split ID in the new layout; not tested.
- Copy-mode selection when trex's take lands mid-drag (the pane moves to its place at trex's size): not tested.
- A gesture pressed in a pane and dragged into the dots or onto the outer border: goes to its owner by the existing gesture rule; not tested there.
- A real outer terminal drawing U+00B7 wide (a CJK locale): the fill is trusted as box drawing is, so it would overflow; not tried on such a terminal.

## Rex Lua prompts

- A reply the server refuses as `bad_request` (a pick id it didn't offer): trex has already closed the prompt, which waits out its timeout on the server; only the fake's acceptance is tested.
- A second `client_prompt_requested` while one is shown or held: the server doesn't send one, and trex answers it `not_supported`; tested only with the fake.
- A prompt held behind another overlay for longer than its timeout: it is dropped unshown; not tried live.
- A prompt open when the connection drops and trex reconnects: closed unanswered, as the server takes trex out; tested only with the fake.
- Two apps showing the same prompt live (trex and Rex.app): the other's answer closes trex's with `client_prompt_ended`; measured with a probe app before step 1, not with Rex.app.
- A pick with many items or long titles on a narrow terminal: rows are cut with …; only a 40-column fake screen is tested.
- A key bound to a Lua action while an earlier action still runs without asking: keys typed meanwhile wait on the server behind the ordered `client.action`; not tried live.
- An action run from a key that queues client actions (`rex.client.queue`): they are only logged; not tried live.
- A binding's `args` passed to its action: only the fake's payload is checked (the private init.lua's actions ignore args).
- A key whose Lua action sits under a sequence starting with it (Rex warns it can't fire): trex sends the key with `client.key`; only the fake's keymap is tested.
- A Lua action on a key the legacy encoding names differently (ctrl+i arriving as Tab): matched by the kitty-protocol name only, as Lua functions are; not tried live.
- A config reload that adds or removes a key's Lua action: refetched by the existing `keymap_changed` path; not tried live for actions.
- Keys typed right after an action key, before its prompt arrives: they go to the pane after the prompt ends (they wait behind the ordered `client.action`); not tried live.
- Holding an action key: each auto-repeat runs the action again; not tried live.
- A key pressed between a config reload and the keymap refetch can run an action that no longer exists: the `not_found` is flashed; not tested.

## Display panes

- A pane whose centre a floating pane covers: its number is drawn at its own centre and cut where the float is in front, never moved into the part that shows; only a test's frame checks this, not a live run.
- A click on the status line or a border while the numbers show: closes them, swallowed; tmux's handling of such a click wasn't measured.
- `-N` with a click, or a paste with `-N`: trex ignores both; tmux was measured only with a key.
- The size label of a pane narrower than it (`3x10` in 3 columns shows `x10`, as tmux does): drawn by the same clipping as every cell, not tested.
- More than 36 panes: numbers past 35 have no key, as in tmux 3.8's letters (checked only up to 11 panes in tmux).

## Killing windows and sessions

- A trex attaching to the session after another trex's emptying of it, before or after that one's `session.list_clients` answer: it is listed as a trex (or not listed yet), so the session is destroyed under it and it shows `[exited]` (the TODO at `sessionEmptied`); too narrow a race to stage on the fake.
- An older trex, without the every-other-client-is-a-trex rule, attached with this one: it is listed as a trex, so this one destroys the session under it (`[exited]`), and when it empties first it sends no destroy itself (this one still does); the fake has only this build's clients.
- A non-trex client listed as "connection lost" keeps an emptied session for up to 60 s, until the server drops it, and a lost trex doesn't: both seen live, not tested beyond the fake's single listed entries.
- A client that isn't trex but calls itself `trex` in its hello: it waives only the clients check, so it can get an emptied session with no blocks destroyed (as if it were a trex leaving) and never one holding a block; the blocks-check tests cover the gate, no impostor client is staged.
- `session.destroy` from a trex while the server's `session_destroyed` and the empty view arrive in the other order: both end in `sessionGone`/`ErrExited`; the fake sends the event only.
- A `rex` command attached to the session for a moment (it lists as a client of kind cli) keeping an emptied session: the same other-client path the Rex.app test covers.
- confirm-before opened while lists wait for the view (the unpinned case of `promptRun`): the shared path command-prompt's tests cover (TestRenamePromptWhileListWaits).
- `C-y` and other control keys at a confirm prompt: tmux 3.4 ignores some (the prompt stays) where trex's single-key prompt takes them as a cancel; the shared Single prompt's key reading, not this feature's.
- confirm-before -b with a rest that opens another overlay (it replaces the confirm prompt, which cancels): follows the shared overlay rule.

## Switching sessions

- Keys typed or commands run between a switch and the server's answer: they act on the old session (a key goes to its pane), where tmux, synchronous, has already switched; lists queued for the old session's view then are dropped at the switch; not tested.
- The connection lost while a switch waits: the switch fails with a message, but if the server had attached the new session and the connection resumes, the client stays attached there too (nothing detaches it); not tested.
- The old session's `session.detach` lost with the connection: a resumed client stays attached to the old session, keeping its blocks; not tested.
- `switch-client -t s:w.p ; cmd`: the rest runs once trex has switched and shows window w, before the view of the pane's focus is in, so `cmd` sees w's pane focused before; only the calls sent are tested.
- Two sessions sharing a label: walked by `-n`/`-p` in the server's order, and `-t` picks the first; only distinct labels are tested.
- A target holding a `.` but no `:` (`-t 1.0`) is taken as a session name, where tmux reads a pane of the current session; not tried.
- A mouse gesture in progress at the switch: abandoned, its releases going to the old session's pane before the detach; not tested.
- A switch while trex is reconnecting: `session.list` fails with no connection and nothing happens (the status line says reconnecting…); not tested.

## Draw path

- A real outer terminal without synchronized output (mode 2026): the cursor-hiding rule was checked with the renderer tests' emulator and against tmux's recorded output, not on such a terminal.
- Two panes holding output at once with different limits running out: the hold timer re-arms for the next pane, but only one pane's limit is tested.
- Copy mode entered, or a reconnect, while a pane holds its output: copy mode clones the partial update (TODO at pane.Clone); a resumed stream keeps the pane and its hold, untested.
- A flood measured on a real terminal emulator's screen: the frame rate, bytes and CPU were measured through a pty only, which renders nothing.
- Link lookups left pending by the budget while a pane holds its output: no test runs out of budget during a hold.
- frameGap and drainMax under a loop slower than the gap (a frame taking longer than 8 ms to build): only measured live at 200x60.
- How often a Rex server splits one program write across stream messages was not measured: such a write, unsynchronized and after a quiet spell, now shows its first piece frameGap before the rest (TODO at loop).
- drainMax: no test fills the loop's inputs for longer than it under synctest, so the bound on draining before a due frame is untested.
- handleChunk's early return for output to a held pane (no frame) is covered only through its effect on what is drawn, not by counting Draw calls.
- PaneDrawer.Invalidate and its client callers (resize, refresh-client, a failed Send, session switch, reconnect): the differential tests call it, but no test checks that each caller does.
- A kept row that isn't "plain" (a wide cell not followed by its spacer) and so is put back with Set: no terminal produced one in the tests.
- The client's use of Renderer.Spare: client tests draw with screens that hand back no frames; only the renderer's own test replays spare frames.
- The hold timer choosing the earliest of several active holds: the two-hold test starts them in the order they run out, so a timer armed for the later one first is untested.
- armHoldTimer's "already armed" guard: no test starts a second hold while the timer is armed for one that runs out sooner and checks that the timer isn't moved.
- A real outer terminal drawing East Asian Ambiguous characters wide (a CJK locale): the renderer places the cell after one explicitly, checked against libghostty drawing ❤ narrow, not on such a terminal.

## Trace mode (trace.go)

- Timings against a real terminal and server: the tests run on the fake clock, so every duration in their traces is 0; only the events, their order and their counts are checked.
- A trace file that fills the disk mid-session: the failure path is tested with a writer that always fails, not one that starts failing.
- The out line's q and the in line's q measured on real goroutines: under synctest the reader's stamp and the loop's clock agree.
- A stream restart or end (out k=restart, k=end), a lone Escape settled at the parser's deadline (an ev numbered as its own input), and a mouse event's ev line: no test traces one.
- The frame line's oob and style fields with a formatted status-style or border style, or with a title or bell queued: no trace test sets one.

## trex's own window (ownwin.go)

- Another client switching the session's window just before a key is typed in trex, before its view reaches trex: the key goes to the other client's window (TODO at assertWin); a race of one view, not staged on the fake or live.
- A Rex Lua action that switches the session's window, live: the private server's config binds none; only the unit test (TestOwnWindowLuaAction) stands in for its view.
- A Lua function in the user's Rex config, reached by a typed key, that switches windows (TODO at sendKey): needs a config binding one; not tried.
- A mouse press forwarded to a program that reports the mouse asserting by itself (forwardMouse): the default binding focuses the pane first, which is what the tests and live run cover; a config without that binding isn't tried.
- trex's window closed while the connection is down: settleWin replaces it at the reconnect's view as at any view; no test drops the connection first.
- The window before trex's closed window when the last window stack is empty, against views reused in place (the unit-test show helper): afterClose needs the previous view's order, which only a fresh view (every server view) gives; covered on the fake server only.
- Two trex clients typing in turn into different windows of one session: each key from the other client's window asserts again, so the session's window flips per keystroke; checked live for a few keys, not under load.
- swap-pane across windows against tmux's focus: trex asserts its window, then follows the server's focus rule and its own focus call; not compared with tmux pane by pane.
- Rex sending new_window's view before its answer: handled both ways (newWindowMade, settleWin), but which order Rex uses wasn't measured.
- Two-pane border halves with a view placing a block twice: there are then two lines, so ActiveBorder falls back to the touching rule; not compared with tmux, which has no such layout. (A tree whose third pane has no room drops that pane, leaving two tiled panes and one line, which is split in halves.)
- The ┼ crossing rule is an approximation of tmux, whose choice follows pane creation order: e.g. a cross layout built `split -h %0; split -v %0; split -v %1; split -h %2` at 20x7 with the bottom-right pane active, tmux colours the ┼ and trex doesn't; with the middle-bottom pane active, tmux leaves out the ┼ at its top-right corner, which trex colours (17 of 1,689 reviewer captures differ).
- Border halves at window sizes below 3 cells along the line, and with pane-border-status on: tmux was measured at lengths 3 to 13 with no pane status lines.
- Which border cells are the active pane's inside a floating layer with splits: tmux has no such layer (split-window beside a float makes another boxed float), so trex keeps the touching rule there, unmeasured against anything.

## Nested sessions (cmd/trex)

- `$REX_BLOCK` in a Rex pane on Linux: only a macOS pane's environment was looked at (REX_BLOCK and REX_BIN_DIR, no REX_SESSION or REX_SERVER).
- A shell that inherits `$REX_BLOCK` outside any pane (a detached job, an ssh session started from a pane with SendEnv): refused only if that block is still open on the server trex connects to; covered on the fake server only.
- target.resolve's answer for a real pane's `$REX_BLOCK`, and for a block that is closing (documented as not_found): only the fake server's, which follows llms.txt.
- Attaching from inside a pane with `$REX_BLOCK` unset, to the pane's own session: trex is then drawn inside itself; not tried live.

## Hover (motion without a button)

- Hover against a live Rex server: only the fake ran; that the server takes `{"action":"motion","x","y"}` with no `button` and no `buttons` and encodes it for a 1003 program is assumed from how drags are sent.
- A real terminal's handling of `?1003l` followed by `?1000h?1002h?1006h` (MouseMotion(false)): only the bytes are tested, not that a terminal goes back to button-motion reports.
- A pane hidden by another pane's zoom, or a minimized floating pane, asking for 1003: tmux counts zoom-hidden panes (measured); trex counts only panes it has a ready mirror of, which wasn't checked for those.
- A program turning 1003 on or off inside a long synchronized update: the frame that would send the change waits for the hold to end (handleChunk), not tested.
- A hover waiting (sendHover) while its pane closes before the answer: dropped by hoverWanted (not shown), tested only for a window switch, a zoom, copy mode and the program turning 1003 off.
- Motion with no button while trex believes a button is held (a lost release): dropped until the next press; not tested (TODO in handleMouse).
- A waiting hover whose pane moves or resizes before it goes: it keeps the cell from when the pointer moved (TODO at hoverAnswered); not tested.
- A refused hover whose async error was dropped (AsyncErrs full): its answer counts a refusal still to come (hoverOut.swallow), so the next block.event refusal is logged rather than shown; not tested.
- Hover under window-size latest in a window another client sizes larger or smaller (Outside layout): the take goes through use as for the wheel; only the plain take is tested.
- A session switch with a hover waiting: dropped in switchTo, not tested.
- An echo that comes more than echoWindow (1 s) after its key, over a slow link, is paced like background output; the window's length wasn't measured against real round trips.
- A key forwarded while focus is moving: the echo window is for the block focused when the key is sent; the focus call racing the key isn't tested.
- An echo whose visible part comes before a mode-2026 begin in the same stream message is taken for the start of an update: no echo, so paced; seen in no program yet.
- A tight bunch of echoes (each less than frameGap after the last): the third and later are paced; measured on the fake server only (TODO at echoState).
