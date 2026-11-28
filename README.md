# trex

A terminal client for [Rex](https://www.superlogical.com/rex): attach to Rex
sessions from any terminal, the way `tmux attach` works.

Rex's server already owns sessions, windows, layouts, PTYs, and key bindings,
so trex is only the client half of tmux. It mirrors each visible pane in a
local [libghostty](https://github.com/ghostty-org/ghostty) terminal and
composites the active window into your terminal.

Status: proof of concept. Works on Linux and macOS against a local Rex server.

## Usage

```sh
trex              # attach to the first session
trex attach work  # attach by label, ID, or ID suffix
trex new [LABEL]  # create a session and attach
trex ls           # list sessions
```

trex finds the server through `$REX_SERVER`, or the default socket
(`$XDG_RUNTIME_DIR/rex/server.sock` on Linux). Pass `-S PATH` to use another.
To use it remotely, ssh to the machine running the Rex server and run trex
there, just as you would with tmux.

Keys go straight to the focused pane (through Rex, so `init.lua` bindings
apply). trex's own commands follow tmux's defaults, after the prefix
`ctrl+b` (change it with `-prefix`):

| Key | Command |
| --- | --- |
| `d` | detach |
| `c` | new window |
| `n` / `p` / `0`–`9` | next / previous / numbered window |
| `%` / `"` | split right / below |
| `o`, arrows | next pane / pane in that direction |
| `z` | zoom the focused pane |
| `x` | close the focused pane |
| `r` | redraw |
| `[` / `PgUp` | copy mode / copy mode, scrolled up a page |
| prefix twice | send the prefix key itself |

Copy mode freezes the focused pane and lets you scroll back through its
history with tmux's default `copy-mode-vi` keys: `h` `j` `k` `l` and the
arrows, `w` `b` `e` (and `W` `B` `E`), `0` `^` `$`, `H` `M` `L`, `g` `G`,
`ctrl+u` `ctrl+d`, `ctrl+f` `ctrl+b` (`ctrl+b` is the prefix unless you
change it), `PgUp` `PgDn`, `ctrl+y` `ctrl+e` (or `K` `J`), `z`, `{` `}`, `P`
to hide the position, `r` to refresh from the pane, and `q` (or `Enter`) to
leave. Copy mode has vi keys only.

Not there yet, and silently ignored when pressed: counts (`5k`), `f` `F` `t`
`T` `;` `,`, `:` (goto line), marks, `%`, `*` and `#`, search, and selection.
Two known differences from tmux: inside a full-screen program (the
alternate screen) there is no shell history to scroll into, and tabs are
stored as spaces, so column positions and paragraph motion on tab-indented
lines can differ.

While attached, trex owns the panes it shows, so they take its size. When
another client (such as Rex.app) takes them back, typing in trex reclaims
them, like tmux's `window-size latest`.

## How it works

| Piece | tmux equivalent | What it does |
| --- | --- | --- |
| `internal/rex` | `client.c`, `proc.c` | Control WebSocket (`rex.control.v1`) and per-pane data streams (`rex.data.terminal.v1`) over the server's unix socket |
| `internal/pane` | `input.c`, `screen.c`, `grid.c` | Restores the stream's Ghostty snapshot, then feeds VT output to libghostty and applies Rex's in-band messages |
| `internal/layout` | `layout.c` (read side) | Turns Rex's fractional split tree into cell rectangles with one-cell borders |
| `internal/render` | `screen-redraw.c`, `tty.c` | Composites panes, borders, and status into a frame; writes only changed cells, inside synchronized output |
| `internal/keys` | `tty-keys.c`, `key-string.c` | Turns terminal input into Rex key events (W3C key codes, US layout), and names and parses keys in tmux's spelling |
| `internal/command` | `cmd-parse.y`, `arguments.c`, `cmd.c`, `key-bindings.c` | Parses tmux command syntax and flags, looks up commands by name, alias, or prefix, and holds the key tables |
| `internal/status` | `status.c` | Draws the status line from a model of the session and its windows |
| `internal/copymode` | `window-copy.c`, `grid-reader.c` | Copy mode's cursor motion and scrolling over a frozen grid, run by tmux's copy-mode command names |
| `internal/client` | `server-client.c`, `cmd-queue.c`, `cmd-find.c`, `cmd-*.c` | The single-owner event loop, with posted callbacks, timers, and requests; trex's commands (`commands_*.go`), their targets, and default bindings; the client overlay and per-pane modes; copy mode over a clone of the pane's terminal |

The protocol is documented by the server itself: fetch
`http://localhost/llms.txt` over its unix socket.

## Building

trex links libghostty-vt statically. It must be built from the ghostty
commit that the pinned `go.mitchellh.com/libghostty` expects, which is the
same binding version Rex's server uses, so snapshots decode. Building it
needs [Zig 0.17](https://ziglang.org/download/).

```sh
make deps          # build libghostty-vt into .deps (native + linux-amd64)
make               # ./trex for this machine
make test
make linux-amd64   # dist/trex-linux-amd64, cross-compiled with zig cc
```

`scripts/pkg-config` stands in for pkg-config on machines without it.

## Not yet

Floating layers, mouse, search and selection in copy mode, connecting to a
remote server directly (over Tailscale), images, Lua prompts
(`rex.ui.pick`), and a session picker.
