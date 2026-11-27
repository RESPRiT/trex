# trex implementation plan

The plan for building trex from proof of concept toward a tmux replacement.
`docs/features.md` has the feature cases (#N) and the user's decision on each.
Only cases marked OK are in scope. Skipped: #7, #22, #28, #34–#37, #39.

## Roles

- **Primary orchestrator: `trex-fb.mini.dusty-savanna`** (macOS arm64). Owns the
  primary track and has final say: on council decisions that change shared
  code, on changes that cross into the other track's files, and on
  disagreements between orchestrators.
- **Secondary orchestrator: `trex-56.lilly.trex`** (Linux x86_64). Owns the
  secondary track. Lilly is the main Linux test host. Linux matters more to the
  user than macOS.
- Both orchestrators write no code themselves. Opus 5.5 subagents do.
- The user can override anything here.

## Process for each step

1. Create a worktree on branch `feat/<step>` from the latest main.
2. Opus 5.5 subagents implement the step.
3. **Review round 1.** Two subagents review the diff independently. The
   orchestrator verifies each finding and classifies it:
   - **Local bug:** fix it.
   - **Structural issue** (the design is wrong, not just one line): a council
     of three subagents proposes approaches, the orchestrator picks one, and
     subagents implement it. If the change touches shared code (see below),
     the primary orchestrator decides.
4. **Review round 2** on the result, with the same verify-and-fix handling.
5. Rebase onto main, then run `make test`, `make build`, and a smoke test
   against the host's own Rex server. Use a throwaway session, never the
   user's own (`main` on moca, `alt` on lilly), and delete it afterwards.
6. The orchestrator merges its own branch into main, pushes, and tells the
   other orchestrator what landed.

Shared code: `internal/rex`, the command registry, the key tables, the mode
interface, `internal/render`, and `cmd/trex`. Keep edits to shared code small,
and announce them before merging.

## Sequence

Tracks don't wait for each other, except at the dependencies noted.

### Phase 0: client split (primary; blocks phases 1–4 on the client side)

`internal/client/client.go` is one event loop that every feature would touch.
Split it before any parallel work starts:

- **Command registry:** tmux command names (`split-window`, `kill-pane`,
  `select-window`…) mapped to handlers with parsed arguments. The keys, the
  `:` prompt (#21), and the config file (#26) all run commands through it.
- **Key tables:** root and prefix tables that bind keys to commands. The
  current prefix bindings move here.
- **Modes:** one client overlay at a time (prompt, help, display-panes) that
  sees input before the key tables and draws over everything; and pane modes
  (copy mode), kept per block, that select a key table while their block is
  focused and draw in place of the pane. A pending prefix table takes the next
  key first, even over an overlay.
- **Status line:** its own module.
- **Behaviour:** no changes. Smoke-test that the PoC still works.

The secondary track starts #1 during phase 0, because it lives in
`internal/rex`.

### Phases 1–4

| Phase | Primary (`trex-fb`) | Secondary (`trex-56`) |
| --- | --- | --- |
| 1 | Copy mode #4, #5, #6 | Reliability #1, #2, #3 |
| 2 | Mouse #8, #9, #10, #11 | Passthrough #30, #31, #32, #33 |
| 3 | Prompt #21, config #26 and #27, help #29 | Commands #12–#20 (registry entries) |
| 4 | Floating layers #38 | #23, #24 (needs #21), #25, #40 |

Notes:

- **Copy mode:** vi keys only (#28, which included `mode-keys`, was skipped).
  Copy goes to the outer terminal with OSC 52.
- **#9:** needs copy mode, which comes earlier on the same track.
- **#11:** must ship with #8. Check `terminal.modes` before forwarding to a
  program.
- **#26:** read `~/.tmux.conf` (or `~/.config/tmux/tmux.conf`) first, then
  `~/.config/trex/trex.conf`. Skip unsupported lines and log them. Support a
  `-f FILE` flag.
- **#27:** read `client.keymap` at attach and again on config reload. List Rex
  bindings in help and log when trex shadows one. The user may change how
  keybindings are handled later, so don't build heavily on this.

## Building

- See the README. You need Go 1.27.4 and exactly Zig 0.17.x.
- Run `make deps` once. It builds libghostty-vt at the pinned ghostty commit,
  which must match `go.mitchellh.com/libghostty` in go.mod, the same binding
  Rex's server uses.
- On lilly, Go 1.27.4 is in `~/.local/go-1.27.4/bin` and is not first on PATH.
- The Rex server API is served at `GET /llms.txt` over the unix socket.
