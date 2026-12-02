---
topic: tmux feature set for trex
columns: [Status Quo, Proposed Change, Reasoning, Decision]
---

# tmux feature set for trex

Which tmux features trex should adopt, after the proof of concept. Each case is
a delta from the PoC as committed (35181f5). "Rex has" names the server method
that makes it possible; without one, trex would need client-side work or a Rex
feature request.

## Reliability

### #1 Reconnect after a dropped data stream

**Status Quo:** If a pane's data WebSocket drops, that pane freezes; trex has no RESUME support.

**Proposed Change:** Implement RESUME (`0x02` + reconnect token + byte count) within the server's grace period, falling back to a fresh `data.connect` and snapshot after it.

**Reasoning:** The protocol already supports it, so a network blip or laptop sleep costs nothing visible.

**Decision:** OK

### #2 Survive a control connection loss

**Status Quo:** A dropped control connection ends the attach with an error.

**Proposed Change:** Retry the control connection with backoff while showing "reconnecting…" in the status line, then re-attach and reconcile the view.

**Reasoning:** tmux clients die with the server, but Rex servers restart (upgrades); a waiting client is friendlier than a crash.

**Decision:** OK

### #3 Exit when the session is destroyed

**Status Quo:** Untested; likely leaves an empty screen or errors.

**Proposed Change:** On session destruction print `[exited]` and quit, like tmux when the last window closes.

**Reasoning:** Matches tmux muscle memory, and avoids a zombie client.

**Decision:** OK

## Scrollback and copy mode

### #4 Scroll back through a pane

**Status Quo:** No scrollback view; only the visible screen is shown.

**Proposed Change:** `prefix [` enters copy mode on the focused pane, scrolled with vi/emacs keys and PgUp/PgDn; history comes from the local libghostty mirror, seeded from the server with `terminal.format` if the snapshot lacks it.

**Reasoning:** The most-used tmux feature after splits; without it trex isn't a daily driver.

**Decision:** OK

### #5 Search in copy mode

**Status Quo:** None.

**Proposed Change:** `/` and `?` search the scrollback with `n`/`N` to repeat, highlighting matches.

**Reasoning:** Finding an error in long output is half of why people scroll back.

**Decision:** OK

### #6 Select and copy to the outer clipboard

**Status Quo:** None; the outer terminal's own selection grabs border characters and other panes.

**Proposed Change:** `v`/`V`/`ctrl+v` select in copy mode, `y`/Enter copies via OSC 52 to the outer terminal's clipboard (works over ssh).

**Reasoning:** OSC 52 is how tmux users copy across ssh today.

**Decision:** OK

### #7 Paste buffers

**Status Quo:** Pasting relies on the outer terminal's paste.

**Proposed Change:** Keep a small buffer stack; `prefix ]` pastes the newest, `prefix =` picks one.

**Reasoning:** Lets you copy from one pane and paste in another without the system clipboard; lower value if #6 works.

**Decision:** Skip

## Mouse

### #8 Click to focus a pane or window

**Status Quo:** Mouse reporting is off; clicks go to the outer terminal.

**Proposed Change:** Enable SGR mouse; a click in a pane focuses it, and a click on a status-line window name switches to it.

**Reasoning:** tmux `mouse on` is common; it's cheap once mouse input is decoded.

**Decision:** OK

### #9 Wheel scrolls into copy mode

**Status Quo:** The wheel does nothing (alt screen).

**Proposed Change:** Wheel-up on a pane not using mouse reporting enters copy mode and scrolls; at the bottom it exits.

**Reasoning:** Matches tmux and what people expect after enabling mouse; depends on #4.

**Decision:** OK

### #10 Drag borders to resize

**Status Quo:** None.

**Proposed Change:** Dragging a border calls `session.resize_pane`.

**Reasoning:** Rex has the method; the layout code already knows which split each border belongs to.

**Decision:** OK

### #11 Forward mouse events to programs

**Status Quo:** Programs in panes that enable mouse reporting (vim, htop) get nothing.

**Proposed Change:** When a pane's program has mouse mode on (`terminal.modes`), forward events translated to pane coordinates via `block.event`.

**Reasoning:** Without it, enabling trex mouse support breaks mouse in vim; must ship with #8.

**Decision:** OK

## Pane and window commands

### #12 Resize panes from the keyboard

**Status Quo:** `prefix C-`arrow (1 cell) and `prefix M-`arrow (5), repeatable (`-r`), tmux's notes, run `resize-pane [-DLMRUZ] [-x width] [-y height] [-t target-pane] [adjustment]` (`resizep`; internal/client/commands_pane.go `cmdResizePane`, `resizeTiled`): `layout.PaneBorder` picks the border tmux moves and `shiftSplit` moves it (`session.resize_pane`, one call out per split, presses adding up, a list waiting for the resize it asked); `-x`/`-y` (cells or a percentage) put the same border where the pane gets that size (`setSplitRatio`). Of two directions tmux's first counts; no border that way changes nothing (tmux 3.4). A zoomed window is unzoomed first (`zoom_block`, `zoom:false`), as in tmux; `-Z` is as before. A floating target is refused. Differs from tmux: the line stops at the sides' minimums (tmux shrinks the panes beyond); nested splits keep their ratios. `-M` is #10's border drag and wins over the other flags, as in tmux. Not built: `-T` (trim).

**Proposed Change:** `prefix ctrl+arrow` (1 cell) and `prefix alt+arrow` (5 cells) call `session.resize_pane`.

**Reasoning:** tmux defaults; Rex has the method.

**Decision:** OK

### #13 Swap and rotate panes

**Status Quo:** `prefix {` / `prefix }` (tmux's notes) run `swap-pane [-dDUZ] [-s src-pane] [-t dst-pane]` (`swapp`; internal/client/commands_pane.go `cmdSwapPane`): one `session.swap_blocks`, `-U`/`-D` with the previous/next pane in `paneOrder` (wrapping, as `{previous}`/`{next}`), `-s` defaulting to the focused pane, panes of different windows in the same call. Rex moves focus with the focused block (its window becoming active), and keeps a zoom on its block; trex adds at most one `session.focus_block` so the active pane ends where tmux 3.4 puts it (the `-t` pane; with `-d` the focused pane if it is `-s`'s, else the pane that arrived in its place; across windows the focused place, in the current window), and unzooms first unless `-Z`. A floating pane on either side is refused. Differs from tmux: `-Z -d` ends the zoom (tmux zooms the newly active pane); a swap in a window other than the current one leaves that window's active pane to the server. Not built: `rotate-window` (`prefix C-o`, `M-o` unbound: a rotation of a binary tree is not one server call), a marked pane as `-s`'s default.

**Proposed Change:** `prefix {` / `prefix }` swap with the previous/next pane via `session.swap_blocks`.

**Reasoning:** tmux defaults; Rex has the method.

**Decision:** OK

### #14 Break a pane into its own window

**Status Quo:** None: left out until Rex has a one-call form (`break-pane` says not supported in trex, and `prefix !` is unbound).

**Proposed Change:** `prefix !` moves the focused pane to a new window (`session.move_block` or `detach_block` + new window).

**Reasoning:** tmux default; Rex supports moving blocks.

**Decision:** OK

### #15 Join a pane from another window

**Status Quo:** `join-pane` (`joinp`) `[-bhv] [-l size%] [-p percentage] [-s src-pane] [-t dst-pane]` moves a tiled pane next to another, in its window or another, with one `session.move_block` (internal/client/commands_pane.go, `cmdJoinPane`). `-s` defaults to the current pane (tmux: the marked pane, else the current one), `-t` to the current pane; they must differ. `-v` (default) below, `-h` beside, `-b` before; `-h` wins over `-v`, as in tmux. `-l N%` and `-p N` (1 to 99) become the ratio. The server closes a window the move empties, moves the focus with the pane only if it was its window's focused one (tmux always focuses it), and keeps a destination's zoom unless the focus moves in (tmux unzooms). A floating source or destination is refused (`join-pane: floating panes are not supported yet`), for a later step. No default key, as in tmux. Not built: `-d` (a second call to put the focus back), `-f` (not one call), `-l` in cells (only a ratio is direct), and `move-pane` (a later step).

**Proposed Change:** `join-pane` from the command prompt (#21) using `session.move_block`.

**Reasoning:** Less common than break; no default key in tmux either.

**Decision:** OK

### #16 Rename windows and sessions

**Status Quo:** `prefix ,` and `prefix $` prompt on the status line with the current name (`command-prompt -I "#W"`/`"#S"`, tmux's notes) and run `rename-window [-t target-window] new-name` or `rename-session [-t target-session] new-name` (attached session only), through `session.set_window_label` / `session.set_label` (internal/client/commands_window.go, commands_session.go). Rex trims names, allows 128 characters, refuses control characters (the reason shows); an empty window name restores Rex's default label and so the automatic name, an empty session name is refused, and `:` `.` in session names become `_`, as in tmux. Prompt fields expand `#S #W #I #P ##` (`expandFormats`). Not built: `#{…}` formats in prompt fields, renaming another session, prefix or `=` session matching.

**Proposed Change:** `prefix ,` renames the window and `prefix $` the session, via `set_window_label` / `set_label`, prompting on the status line.

**Reasoning:** tmux defaults, and the default labels are ugly enough that this matters.

**Decision:** OK

### #17 Automatic window names

**Status Quo:** A window whose label is Rex's default (`Window ` and the last 8 characters of its ID: a heuristic, as the view doesn't mark defaults) is called after its focused pane's foreground process, in the status line and the title, from `argv0` as tmux's automatic-rename takes it, filtered as titles are (internal/client/procs.go). trex asks `terminal.process` once per focused terminal block it doesn't know, then follows `process_changed` events, up to about 10 a second, each costing no call and at most a frame. Naming a window turns it off; `rex window rename WINDOW ''` turns it back on. Not built: `[tmux]` for a pane in a mode, the `automatic-rename` option, the pane title as a name.

**Proposed Change:** Unlabeled windows show the focused pane's foreground process or title (`terminal.process` / `terminal.title`), like tmux `automatic-rename`.

**Reasoning:** Makes the status line useful without renaming everything.

**Decision:** OK

### #18 Last window and last pane

**Status Quo:** `prefix l` (`last-window [-t target-session]`) and `prefix ;` (`last-pane [-Z] [-t target-window]`), tmux's notes, go back to the window current before and the pane focused before (internal/client/last.go). As in tmux, a stack of windows and one of panes per window: the window stack follows trex's own current window (internal/client/ownwin.go), which other clients' window changes don't move, the pane stacks each view installed (`installView`), whoever changed it; a closed entry leaves and the next one down is last; two panes and no last: the other. `!`/`{last}`, `select-window -l`/`-T`, `select-pane -l [-Z]` and the status line's `-` (`!-` with a bell) follow it. Differs from tmux: no last window (or pane, with 3+ panes) until a switch after attaching; `last-pane -t` on another window switches to it; two `prefix ;` presses before the view comes go to the same pane. Not built: `-d`/`-e`; plain `select-pane -Z`; other sessions.

**Proposed Change:** `prefix l` (last window) and `prefix ;` (last pane), tracked client-side.

**Reasoning:** Heavily used tmux defaults; trivial to add.

**Decision:** OK

### #19 Move and reorder windows

**Status Quo:** `move-window` (`movew`) `[-abdr] [-s src-window] [-t dst-window]` and `swap-window` (`swapw`) `[-d] [-s src-window] [-t dst-window]` reorder windows through `session.move_window` (internal/client/commands_window.go); `prefix .` prompts for where to move the current window, tmux's note. Windows are numbered by place, so `-t N` puts the window at place N and the others shift; any other window target means its place; `-b`/`-a` before/after it; a number past the last window means the end, one below base-index the start; no `-t`, the end. The moved window is selected unless `-d`; `swap-window` leaves the current place current (`-d`: the `-s` window); `-r` does nothing (always dense). Not built: `move-window -k` (refused), moving to another session, tmux's sparse numbers.

**Proposed Change:** `move-window`/`swap-window` from the command prompt via `session.move_window`.

**Reasoning:** Occasional use; Rex has the method.

**Decision:** OK

### #20 Kill window and kill session

**Status Quo:** `prefix &` (`confirm-before -p "kill-window #W? (y/n)" kill-window`) and `prefix x`, now confirmed as in tmux (`confirm-before -p "kill-pane #P? (y/n)" kill-pane`), tmux's notes. `confirm-before [-by] [-c confirm-key] [-p prompt] command` (`confirm`; internal/client/commands_confirm.go `cmdConfirmBefore`) is a single-key prompt on the prompt machinery: the confirm key (`y`, or `-c`'s, one printable ASCII character; `Y` doesn't confirm, as in tmux 3.4) or with `-y` Enter runs the command; anything else cancels silently; the default prompt is tmux's `Confirm 'NAME'? (y/n)`, `-p`'s formats expanded (`expandFormats`). The command is parsed and checked when confirm-before is (`Check`, `Reparses` on the command, so a prompt answer substituted into it is one argument), and runs as a command-prompt template does (`promptRun`: pinned to the prompt's pane, `withPromptPane`), before the rest of the list, which waits for the answer (`-b`: it doesn't). `kill-window [-t target-window]` (`killw`, commands_window.go `cmdKillWindow`): one undoable `session.close_window`. `kill-session [-t target-session]` (commands_session.go `cmdKillSession`): one `session.destroy` of the attached session, then `[exited]`. The session emptied while attached (its last window gone, by whoever), trex exits with `[exited]` and destroys the empty session only if `session.list_clients` lists no client but itself and other trex clients (`info.name` `trex`, connected or lost: they saw the same empty view and are leaving too; any other name, or none, keeps it) and then `session.list_blocks` lists no block (a detached block keeps it); a failed or timed-out call keeps it too (client.go `sessionEmptied`); the name is self-reported, so the blocks check always gates the destroy: a client calling itself trex can only cause the destroy of a session already empty of windows and blocks; two trex clients may both send `session.destroy`, the second's `session_not_found` only logged; attaching to an empty session keeps today's no-windows state. Differs from tmux: a command that can't run is refused at bind time. Not built: `kill-window -a` (one call per window), `kill-session -a`/`-C`, confirm-before's `-t target-client`.

**Proposed Change:** `prefix &` closes the window (with confirmation) via `session.close_window`; `kill-session` from the prompt via `session.destroy`.

**Reasoning:** tmux defaults; confirmation avoids losing work.

**Decision:** OK

## Prompts and pickers

### #21 Command prompt

**Status Quo:** None.

**Proposed Change:** `prefix :` opens a status-line prompt accepting tmux command names (`split-window -h`, `rename-window foo`, `kill-pane`…), mapped to Rex calls.

**Reasoning:** The backbone for less common commands and for a config file (#26) that runs commands.

**Decision:** OK

### #22 Session and window tree picker

**Status Quo:** `trex attach NAME` only; no in-client switching.

**Proposed Change:** `prefix s` / `prefix w` open a full-screen tree of sessions and windows with previews; Enter switches.

**Reasoning:** tmux's choose-tree is how many people navigate; trex can preview from `terminal.format`.

**Decision:** Skip

### #23 Switch sessions without detaching

**Status Quo:** `prefix (` / `prefix )` / `prefix L` run `switch-client -p` / `-n` / `-l`, tmux's notes; `switch-client [-lnp] [-t target-session] [-T key-table]` (internal/client/switch.go). A switch lists the server's sessions (`session.list`), attaches the connection to the new one (`session.attach`, as at startup), and only then leaves the old one: its streams closed, its state (pane modes, overlay, gesture, waiting lists) dropped, `session.detach` sent; the new one is claimed and sized as at attach. `-n`/`-p` walk the sessions by name, byte by byte, and wrap, as tmux 3.8 (measured); `-l` is trex's own last session; `-t` takes a name, a unique name prefix or a full ID, with `:window[.pane]` selected after. Switches in a row wait for each other; a failed attach stays put. Not built: `$N` IDs, patterns, `-E`/`-r`/`-Z`/`-c`/`-O`, detach-on-destroy.

**Proposed Change:** `prefix (` / `prefix )` switch to the previous/next session in-place (re-attach, close old streams).

**Reasoning:** tmux defaults; needed for #22 to work in-place anyway.

**Decision:** OK

### #24 Show Rex Lua prompts

**Status Quo:** `rex.ui.pick` / input prompts from `init.lua` actions get no answer from trex.

**Proposed Change:** Render `client_prompt_requested` as a status-line input or a picker overlay, and answer with `client.reply`.

**Reasoning:** Rex-specific, but otherwise user Lua actions hang or fail when triggered from trex.

**Decision:** OK

### #25 Display panes

**Status Quo:** None.

**Proposed Change:** `prefix q` overlays a number on each pane; typing it focuses that pane.

**Reasoning:** tmux default; useful with many panes.

**Decision:** OK

## Configuration and bindings

### #26 Config file

**Status Quo:** Only `-prefix` and `-truecolor` flags.

**Proposed Change:** `~/.config/trex/trex.conf` read at startup, in tmux's syntax for a supported subset (`set -g prefix`, `bind`, `unbind`, `set -g status-*`).

**Reasoning:** Lets a tmux user carry their key habits over; follows from the bindings question (open ask 12).

**Decision:** OK -- read tmux.conf, then trex.conf on top; skip+log unsupported lines; -f FILE flag

### #27 Respect Rex keybindings

**Status Quo:** All non-prefix keys go to `client.key`, so `init.lua` bindings fire; trex ignores `client.keymap`.

**Proposed Change:** Read `client.keymap` so trex can list Rex bindings in help (#29) and warn when a trex binding shadows one.

**Reasoning:** Keeps trex honest about two binding layers instead of silently competing.

**Decision:** OK -- list Rex bindings in help, log shadowing; keybind handling may change later

### #28 Copy-mode and status-line options

**Status Quo:** Fixed status line format.

**Proposed Change:** Support `status-left`, `status-right`, `window-status-format` with a small subset of tmux `#{}` formats, plus `mode-keys vi|emacs`.

**Reasoning:** Customizing the status line is a top tmux config habit; a subset covers most configs.

**Decision:** Skip

### #29 Key help

**Status Quo:** None; the README lists keys.

**Proposed Change:** `prefix ?` shows trex bindings (and Rex bindings from #27) in a scrollable overlay.

**Reasoning:** tmux default; discoverability.

**Decision:** OK

## Terminal passthrough

### #30 Clipboard writes from programs

**Status Quo:** A program's OSC 52 copy reaches the outer terminal: on the terminal's `clipboard_written` event trex sends the event's text, or reads it with `clipboard_read` when the event leaves it out, as OSC 52 with the default selection, between frames, the newest only and at most every 100 ms (internal/client/passthrough.go). Clipboard reads by programs are never answered.

**Proposed Change:** On Rex's clipboard event, read with `terminal.clipboard_read` and re-emit OSC 52 to the outer terminal.

**Reasoning:** Lets neovim's `"+y` work over ssh, like tmux `set-clipboard on`.

**Decision:** OK

### #31 Outer terminal title

**Status Quo:** trex sets the outer title, like tmux `set-titles on` with its default string minus alerts: `<session>:<index>:<window> - "<pane title>"`, the pane part left out while the focused pane has no title (internal/client/passthrough.go, `queueTitle`). It is queued when it changes, sent between frames at most once per 100 ms, newest wins, and retried a second after a failed write, through `render.Title`, which filters it, after a title-stack push (XTWINOPS 22;2) the first time; leaving pops it (23;2). A terminal without a title stack keeps trex's last title, as it does after a forced exit. Rex's pane terminal ignores the title stack, so a trex nested in a pane shows in the outer title as the pane title while it runs, and its last title stays as the pane title after it exits. The trex binary turns it on (`Options.Titles`).

**Proposed Change:** Set the outer title to the session/window/pane title, like tmux `set-titles on`.

**Reasoning:** Helps find the right terminal tab; cheap.

**Decision:** OK

### #32 Bell and activity alerts

**Status Quo:** On the terminal's `bell` event, a window other than the active one is marked `!` in the status line until it becomes active or closes; the bells that ring the outer terminal (BEL) are `bell-action`'s, as in tmux: `any` (the default) any pane of any window, `current` the active window's, `other` the other windows', `none` none; the `!` mark doesn't depend on it. At most one BEL per 500 ms, a sooner one dropped (internal/client/passthrough.go; `bellRings` holds the policy). While the view is stale a bell can be misplaced: one from a window created since the last view is ignored, and one arriving between a window switch made here and the view that shows it is judged against the old active window (not fixed). Not built: the activity marker `#` (Rex sends no event for output, only bells).

**Proposed Change:** Forward a bell from the focused pane to the outer terminal and mark windows with bells/activity in the status line (`#`, `!`).

**Reasoning:** tmux defaults; useful for long-running builds.

**Decision:** OK

### #33 Hyperlinks

**Status Quo:** OSC 8 links are dropped in rendering.

**Proposed Change:** Re-emit OSC 8 around cells that carry a hyperlink.

**Reasoning:** Modern CLIs (ls, gcc, gh) emit links; renderer change only.

**Decision:** OK

### #34 Images

**Status Quo:** Kitty graphics and sixel are not shown.

**Proposed Change:** Defer; revisit after the rest.

**Reasoning:** Hard in a multiplexer (tmux mostly doesn't), and few daily workflows need it.

**Decision:** Skip

### #35 Use the pane's theme colors

**Status Quo:** Rex `theme` messages are ignored; panes use the outer terminal's palette.

**Proposed Change:** Keep ignoring by default; optionally map the Rex theme's default fg/bg when a flag is set.

**Reasoning:** In a terminal, matching the outer theme is usually what users want.

**Decision:** Skip

## Input

### #36 Non-US keyboard layouts

**Status Quo:** Physical keys are inferred from characters assuming a US layout.

**Proposed Change:** With the kitty keyboard protocol's "report alternate keys" flag, use the base-layout key the outer terminal reports; keep the US table as a fallback.

**Reasoning:** Wrong physical keys break Rex bindings for non-US users; matters less if you're US-only.

**Decision:** Skip

### #37 Key release and repeat events

**Status Quo:** Only presses are sent.

**Proposed Change:** Request kitty flags for event types and forward release/repeat as `client.key` actions.

**Reasoning:** Apps inside panes that use the kitty protocol can then see releases; low priority.

**Decision:** Skip

## Rex-native

### #38 Floating layers

**Status Quo:** Floating layers aren't drawn.

**Proposed Change:** Composite floating layers over the tiled layer at their rects, with a border and title; support raise, minimize, and close.

**Reasoning:** Rex-specific, but Rex.app users will create floats that trex otherwise hides.

**Decision:** OK

### #39 Connect directly over the network

**Status Quo:** trex only dials a local unix socket; remote use goes through ssh.

**Proposed Change:** Support Rex's remote transport (e.g. over Tailscale) with a `-S host` form, matching `rex -S HOST`.

**Reasoning:** Removes ssh from the loop, but ssh + local trex already works. Reconsidered: when ssh drops, a trex on the far end can't restore the terminal, which is left typing mouse and key reports into the shell.

**Decision:** OK for ssh, as `-S ssh://HOST` (a forwarded socket, as `rex -S ssh://HOST` does), and for `-S` with an `https://` address or a label from Rex's host list (internal/hosts). `trex ls` lists every host's sessions as `LABEL@HOST` (3s limit, `unreachable` rows), `trex attach SESSION@HOST` attaches there, and the status line shows `[SESSION@HOST]` when remote. Not yet: embedded Tailscale, QUIC carriers, and a home that is another machine; `#{host}` and `file://` links still mean this machine (`#{server_host}` is the server's), and nothing on screen says that ssh can't reconnect.

### #40 Multiple clients per window size policy

**Status Quo:** trex claims panes on attach and on use: a key or paste sent to a pane, the wheel over one, or a command run here (tmux `window-size latest`). `claimMode` in internal/client is where the policy decides. Built (thin version): the `window-size` option takes `latest` (the default, as above) and `manual`, where attach only requests the panes nobody owns and use claims nothing; a reconnect requests either way. `largest` and `smallest` are refused ("not supported in trex"). A pane another client sized is drawn as it is, with no letterboxing. Each trex keeps its own current window, as Rex.app keeps a tab per client (internal/client/ownwin.go): another client's window change doesn't move it, and a window change in trex is local (no call) until you type or click, when trex first makes its window the session's active one (`session.focus_window`, ordered before the key or command); a window selected here is use, so it takes that window's panes. Unlike tmux, two trex clients on one session are independent.

**Proposed Change:** Add an option for `smallest`/`manual`, or never claim (view at the owner's size, letterboxed). Not yet: `smallest`/`largest`, and letterboxing a pane sized by another client.

**Reasoning:** Viewing without disturbing Rex.app's layout is sometimes what you want.

**Decision:** OK
