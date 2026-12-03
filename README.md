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
trex attach work@studio  # attach to work on the host studio (below)
trex new [LABEL]  # create a session and attach
trex ls           # list sessions, here and on each host
```

`trex`, `trex attach` and `trex new` refuse to run inside a pane of the
server they connect to, as tmux does (`sessions should be nested with
care, unset $REX_BLOCK to force`, exit status 1); a pane of another
server is not refused, and `trex ls` works anywhere.

trex finds the server through `$REX_SERVER`, or the default socket
(`$XDG_RUNTIME_DIR/rex/server.sock` on Linux). Pass `-S PATH` to use another.
To use it remotely, either ssh to the machine running the Rex server and
run trex there, just as you would with tmux, or run trex here with
`-S ssh://[USER@]HOST[:PORT][/SOCKET]`, which forwards the server's socket
over ssh (`trex -S ssh://devbox attach work`), or name a host (below). Then trex isn't on the far
end of the connection: when it drops, trex shows `reconnecting…` and
comes back when ssh can connect again, instead of leaving your terminal
in trex's modes. The other machine needs a running Rex server, but not
trex; the config files read are this machine's, and can test for it with
`%if "#{server_host}"`. A dead connection is
noticed after about 45 seconds. ssh may ask for a password or a host key
at the start, but not after: where it has to ask, trex says so, and
can't reconnect by itself. Without `/SOCKET`, trex looks for the
server's default socket.

`-S` also takes the label of a host, as `rex -S` does (`trex -S studio
attach work`). The hosts are the ones Rex.app and `rex hosts` show, kept by
this machine's Rex server; trex reads that list and doesn't change it. If
your home (`rex home`) is another machine, trex doesn't see its hosts. The
host's addresses are tried in order. An address is any of:

- a socket's path (with a `/` in it), or `unix:///PATH`
- `ssh://[USER@]HOST[:PORT][/SOCKET]`
- `https://HOST[:PORT][/PATH]` or `http://` the same, such as a server on your
  tailnet
- `HOST:PORT`: https, then http
- `HOST`, if no host in the list and no socket in the working directory is
  called that: https, then https and http on port 7297

Plain http is not encrypted except by the network it runs over, such as a
tailnet. Both follow `HTTPS_PROXY`, `HTTP_PROXY` and `NO_PROXY`. A label is matched whatever its case, and a name with a port is
always an address. trex doesn't start a Rex server to read the list from.

`trex ls` lists this server's sessions, then each host's as
`LABEL@HOST` (`work@studio`), the form `trex attach` takes; a session
without a label is `@HOST`, attached by its ID (`ID@HOST`). It asks the hosts all at once and waits at
most 3 seconds: a host trex can't list (no answer, or an error) gets a
row saying `unreachable`, and why on stderr. Over ssh, a host that would need a
password or a new host key is unreachable, as ssh can't ask while the
others are listed. A host that is this server (by the `host_id` it
reported) isn't listed twice. `trex ls -l`, or `trex -S … ls`, lists one
server's sessions only, by their labels.

`trex attach SESSION@HOST` attaches to SESSION on HOST (a host's label or
an address), as `trex -S HOST attach SESSION` does, and `@HOST` to its
first session. A session of this server labelled `SESSION@HOST` exactly
is attached instead, and with `-S` the target is always that server's.
While attached to another server, the status line names the session as
`[work@studio]`.

trex needs a UTF-8 terminal: in a
Latin-1 one, the bytes 0x80 to 0x9F inside valid UTF-8 text, in panes as
anywhere, act as C1 control characters.

trex doesn't pass every character in a pane on to your terminal. It
drops control characters; the bidirectional embedding, override and
isolate controls, which could make a pane's text read as something
else or reorder what your terminal shows beside it; the line and
paragraph separators, the interlinear annotation characters, and tag
characters outside a flag; and currently the other invisible
default-ignorable characters too, such as the bidi marks LRM, RLM and
ALM, zero-width spaces, soft hyphens, mid-line byte order marks and
Hangul fillers (there is no option: whether these go too is a
build-time choice, pending a decision). It keeps emoji sequences
(joiners, variation selectors, skin tones, keycaps, and the tags of
flags such as England's), the joiners and non-joiners scripts such as
Persian and Devanagari need, and combining marks. A dropped character
that had a cell of its own, such as a DEL or a soft hyphen, shows as a
blank cell. With grapheme clustering on, as Rex sets it for panes by
default, libghostty itself discards most of these characters before any
cell holds them; what still reaches cells is mostly DEL, the soft
hyphen, the interlinear annotation characters and tags. Copy mode copies what the pane holds, not what trex
drew, so a copy can include characters trex didn't show. On a terminal
that lays out right-to-left text itself, right-to-left text that relies
on LRM or RLM may show its punctuation on the other side.

Areas a program erases, inserts or scrolls in with a background color
set (a screen cleared in a color, a status bar filled to the edge, vim's
line ends with a colored background) keep that background color, as
the terminal types Rex gives panes (`xterm-rex`, or `xterm-256color`
where that isn't installed) advertise (`bce`).

Panes and your terminal can disagree about what is one character. On
a terminal that clusters graphemes itself (Ghostty, kitty, WezTerm), a
pane with grapheme clustering off (a program reset mode 2027) shows a
skin tone, a flag's second letter, a Hangul part or a spacing vowel
sign in the cell on its left, and nothing after it shifts. The one
exception: a prepended mark such as an Arabic number sign (U+0600 to
U+0605) before a wide character or another such mark joins it, and the
rest of the row shifts left by one column. On a terminal that doesn't
cluster (xterm, Alacritty), the parts of a pane's cluster spill into
the columns after it (a family of four takes 8 columns, 6 past its own
2) until those cells are written again, and a cluster the terminal
draws narrower than the pane did (a keycap, or ❤️) leaves its last
column showing what was there before. A letter with combining marks
(such as a decomposed é) in your terminal's last column shows whole on
a terminal that clusters. Of those that don't, Ghostty with
`grapheme-width-method = legacy` and tmux (3.4, as the outer terminal)
show the letter alone and put its marks on the character before it, or
nowhere if that cell is empty; others haven't been checked.

Keys go straight to the focused pane (through Rex, so `init.lua` bindings
apply). trex's own commands follow tmux's defaults, after the prefix
`C-b` (change it with `-prefix` or `set -g prefix`, below):

| Key | Command |
| --- | --- |
| `d` | detach |
| `c` | new window |
| `n` / `p` / `0`–`9` | next / previous / numbered window |
| `l` | the last window (the one current before) |
| `(` / `)` / `L` | previous / next / last session |
| `%` / `"` | split right / below |
| `o`, arrows | next pane / pane in that direction |
| `;` | the last pane (the one focused before) |
| `z` | zoom the focused pane |
| `C-`arrows / `M-`arrows | resize the focused pane 1 / 5 cells that way (repeatable) |
| `{` / `}` | swap the focused pane with the previous / next one |
| `x` | close the focused pane, after `kill-pane N? (y/n)` |
| `&` | close the current window, after `kill-window NAME? (y/n)` |
| `q` | show the pane numbers; typing one focuses that pane |
| `,` / `$` | rename the window / the session |
| `.` | move the window (prompts for where) |
| `r` | redraw |
| `[` / `PgUp` | copy mode / copy mode, scrolled up a page |
| `:` | command prompt |
| `?` | list the key bindings |
| prefix twice | send the prefix key itself |

The window list shows each window as tmux's default
`window-status-format` does: its flags are `!` for a bell, then `*` for
the current window or `-` for the last one, then `Z` when a pane is
zoomed (`1:vim*Z`, `2:sh!-Z`), and a window with none shows a space in
their place, so names rarely move when the current window changes.

The status line follows `status` (`off` gives its row to the panes),
`status-position` (`top` or `bottom`) and the row's colours from
`status-style`, `status-bg` and `status-fg`, as in tmux: `status-bg` and
`status-fg`, unless `default`, win over `status-style`'s colours; the
active window is the row's style in bold, a window with a bell it
reversed. A `status-style` with a format (`#{…}`) is expanded each
time the row is drawn, as in tmux, so a user option it reads (`set -g
@name value`) takes effect without setting the style again; trex
expands the formats `if-shell -F` knows plus `#{?cond,a,b}`,
`#{m:pattern,string}` (with `/i` and `/r`), `#{!!:…}`, `#{@name}`,
`#{server_host}` and `#{client_tty}` (your terminal's path). Unlike tmux, `status` 2 to 5
shows one line; in a style trex takes `fg=`, `bg=`, `default` and
attributes. A style that, once expanded, holds anything else (a format
trex doesn't have, `#(…)`, `align`, `range` and the like, a colour name
other than tmux's eight) isn't applied at all: the row keeps the last
`status-style` trex took, or the default green, and a skipped line says
so: for a style without a format, when it is set (a message at the
prompt); for one with a format, when the row is next drawn and whenever
the result changes, in `show-messages` (without the file and line, and
not counted in the load's skips) and, if the style was set at the prompt
or by a key, as a message too. A config file's formatted style made
invalid by a user option set at the prompt says so only in
`show-messages`. tmux refuses such a
value when it is set if it has no format, and with one draws the row
with no style (the terminal's own colours), where trex keeps the last
look; the rest of the
status options (`status-left`, `status-right`, `window-status-*`,
`status-justify`) have no effect. With `status off`, as in tmux, a
message or the prompt takes the row the status line would have, over
the panes, while it shows, and the pending prefix doesn't show; the
focus warning (`focus: hidden pane`) does the same, for as long as it
holds, hiding the pane row and any cursor under it.

The borders between panes follow `pane-border-style`, and where they
are the focused pane's `pane-active-border-style`, by tmux's rules for
which cells those are, as far as trex can follow them. With exactly two tiled panes and
`pane-border-indicators` `colour` (the default) or `both`, each pane
has only its part of the line between them: of a line n cells long,
the left or top pane has the first n/2+1 (n/2 rounded down), the other
the rest, and the line's cell in the outer border when another client
sizes the window. Otherwise, and with `off` or `arrows`, a cell is the
pane's where it touches it, diagonally too. Unlike tmux: at a `┼`
where four panes meet, tmux leaves out a pane chosen by the order the
panes were created, which trex can't see, so trex approximates it by
leaving out the pane below and right of the `┼` (right for the usual
order of splits, not for every one); trex draws no arrows for `arrows`
and `both`; and inside a floating layer (tmux's floating panes have no
splits) a border is the focused pane's wherever it touches it. The two
styles also colour a floating pane's box (active while it holds the
focused pane) and, while another client sizes the window, its outer
border and the dots outside it (in `pane-border-style`). Their `fg=`, `bg=` and attributes are drawn, a
colour not named being the terminal's, as in tmux. Each is read as
`status-style` is: one with a format is expanded each time a frame is
drawn (for the focused pane), and one trex can't take whole isn't
applied at all, the borders keeping the last value taken, said once.
Unlike tmux: unset, the borders keep trex's colours (grey, palette 8,
and green), where tmux's defaults are `fg=themelightgrey` and a format
choosing the active colour by the pane's state (modal, marked,
synchronized, in a mode); both are expanded for the focused pane, where
tmux expands them for each pane; a formatted value that comes out
invalid keeps the last look, where tmux draws those borders with no
style; and `align=` and the like in a formatted value make it invalid,
where tmux skips them. `set -a` on either option while it is unset
doesn't work: it appends to tmux's default, which trex can't take
(`themelightgrey`, and a format reading the pane's state), so the result
is refused as a whole.

`prefix :` opens tmux's command prompt on the status line. Type a
command line in tmux's syntax, such as `split-window -h` or
`select-window -t 2`; several commands can be joined with ` ; `. The
commands are trex's (those its key bindings run, plus `list-keys`,
`kill-session` and the binding, option and config commands below), by their tmux names, aliases,
or any prefix unambiguous among tmux's commands; an unknown one shows
`unknown command: …`, one of tmux's that trex lacks (`break-pane`,
say) `not supported in trex: …`, and nothing on the line runs. The first
command, and any before a command that changes the view (a split, a
window or pane change, a kill), run against the pane that was focused
when the prompt opened, even if the focus has moved since; those after
act as a key binding's do, on the view the command before them made (see
below). Enter on an empty line does nothing; Escape or `C-c` cancels; Up
and Down walk the prompt's history, kept while trex runs. The line edits
with tmux's emacs keys, without Tab completion.

`prefix ,` renames the current window and `prefix $` the session: the
prompt starts with the current name (for a window without a name of its
own, its automatic name), and Enter sets what it holds, as tmux's
`command-prompt -I "#W" { rename-window "%%" }`; Escape leaves the name
alone. The commands are `rename-window [-t target-window] new-name`
(`renamew`) and `rename-session [-t target-session] new-name`
(`rename`), whose `-t` can only name the attached session: by its
label, alone or before a `:` (`-t work:0`), or by its full ID
(`session:…`) alone. As in
tmux, each `:` and `.` in a session name becomes `_`, and an empty
session name is refused (`rename-session: name is empty`), a name of
only spaces too. The status line and the title follow. Where they
differ from tmux, as Rex's labels do: spaces at either end are dropped;
a name may be at most 128 characters and hold no control character
(`rename-window: name must be at most 128 characters`), so Enter on a
long automatic name, which can be longer, is refused too; an empty
window name, typed or accepted from an emptied prompt, gives the window
back Rex's default label and so its automatic name, where tmux names it
nothing; two sessions may share a name; and a session renamed outside
trex may hold a `:`, which then can't be named in a target's session
part. A name accepted at `prefix ,` or `prefix $` goes into the command
history, as in tmux, so `prefix :` and Up offer it.

`prefix x` and `prefix &` ask first, as tmux's do (`confirm-before -p
"kill-pane #P? (y/n)" kill-pane` and `… "kill-window #W? (y/n)"
kill-window`): `y` closes the pane or the window, any other key leaves
it. `confirm-before [-by] [-c confirm-key] [-p prompt] command`
(`confirm`) is tmux's: one key, the confirm key (`y`, or `-c`'s: one
printable character) runs the command, and with `-y` so does Enter;
the prompt is `-p`'s, with `#S`, `#W`, `#I`, `#P` and `##` expanded,
or `Confirm 'NAME'? (y/n)`. As in tmux 3.4, `Y` doesn't confirm; the
rest of a list waits for the answer (with `-b`, it doesn't); the
command acts on the pane and window the prompt was opened for, even if
another client has switched windows since. Unlike tmux, a command that
can't run (`confirm-before nosuch`) is refused when it is bound, not
when the key is answered. `kill-window [-t target-window]` (`killw`)
closes a window and every pane in it; `kill-session [-t
target-session]` destroys the attached session (`-t` can only name it,
as `rename-session`'s), detaching every client, and trex exits with
`[exited]`. Not yet: `kill-window -a`, `kill-session -a` and `-C`.

When the session loses its last window while trex is attached (the last
window or pane killed, its shell exiting, another client closing it),
trex exits with `[exited]` (status 0), as tmux does. It removes the
session only if the only other clients attached are trex clients
(they exit too) and no detached program is left in it. Any other kind
of client (Rex.app, `rex attach`, a client that disconnected in the
last minute and isn't a trex) keeps the empty session, and `rex` can
list and remove it. Attaching to a
session that is already empty doesn't end trex: it shows only the
status line, and `prefix c` makes a window. trex also exits with
`[exited]` when the session is destroyed under it.

Each trex keeps its own current window, as Rex.app keeps its own tab,
which differs from tmux: two trex clients on one session each keep
their own current window, and another client changing window (Rex.app,
another trex, a script) doesn't move trex. The window trex shows
becomes the session's when you type or click in it (Rex applies keys
and some commands to the session's window), or when trex leaves the
session (a detach, a switch to another session), so attaching again
comes back to it; changing window in trex alone doesn't move the
session or other clients. If another client
closes trex's window, trex goes where tmux would: the last window, or
else the one before it.

`prefix l` (`last-window`, `last`) goes back to the window that was
current before this one, and `prefix ;` (`last-pane`, `lastp`) to the
pane focused before this one in the window, so pressing either again
goes back and forth; the status line marks the last window with `-`
after its name (`1:vim-`, after a bell's `!`: `1:vim!-`). As in tmux,
trex keeps a stack of the windows that were current, and one of panes
per window, so a window's last pane survives a trip to another window,
and when the last window or pane closes, the one before it in the stack
takes its place; with nothing left, `no last window` or `no last pane`,
except that, as in tmux, `last-pane` in a window of exactly two panes
(floating ones counted) goes to the other one (the `!` target doesn't).
The window stack is this trex's own (another client's window changes
don't touch it); the pane stacks follow what the server shows, whoever
made the change (another client, a click, a Lua binding). Both are by
ID, so moving or renumbering windows changes nothing; they last
through a reconnect, but start empty when trex attaches (tmux's server
remembers the last window for any client; the two-pane rule above
still works), and only pane changes trex saw count: a pane focused
only between two of the server's updates isn't remembered. When the
current window closes, trex shows the last one, as tmux does; when the
current pane closes, Rex picks the pane to focus; either way the last
is then the next one down the stack. The
commands are `last-window [-t target-session]`, whose `-t` can only
name the attached session (as `rename-session`'s), and `last-pane [-Z]
[-t target-window]`, where `-Z` keeps a zoomed window zoomed, on the
last pane; tmux's `-d` and `-e` (input off and on) aren't there. tmux's
`select-window -l` and `select-pane -l` (with `-Z`, and winning over
`-U`, `-D`, `-L` and `-R`, as in tmux) do the same, and `select-window
-T` goes to the last window when its target is already current; plain
`select-pane -Z` isn't there. In a list, a command after another sees
what the one before changed: `select-window -t 2 ; last-window` comes
back. Unlike tmux, `last-pane -t` on another window switches to it (see
below), and `prefix ;` pressed twice before the server has shown the
first switch (on a slow link) goes to the same pane again, where tmux
goes back; so does `prefix o` in a window with
floating panes.

`prefix (` and `prefix )` (`switch-client -p`, `-n`) switch to the
previous or next session on the server, in place, and `prefix L`
(`switch-client -l`) back to the session attached before; as in tmux,
the sessions go by name, byte by byte, and wrap, and with no session
to go back to `-l` says `can't find last session`. `switch-client -t
target-session` switches to the session named by its name, a prefix
of one name only, or its full ID (`session:…`), saying `can't find
session: …` for none; with a window or pane after it (`-t work:2`,
`-t work:2.1`) it selects that too, and a window or pane it can't find
there stops the switch, as in tmux. `-n` wins over `-p`, `-p` over
`-l` and `-l` over `-t`; a switch to the attached session does
nothing. trex leaves the session it switches from (which keeps
running, its blocks passing to the other clients in line for them)
and attaches the new one as `trex attach` does, sizing its panes for
this terminal under `window-size`; the status line and the title
follow, and a reconnect comes back to the new session. If the session
has gone meanwhile, trex stays where it was, with the message. Unlike
tmux: copy mode, and anything else open on the old session (a
prompt, the pane numbers), ends with the switch, since trex's pane
modes are its own; keys arriving in the same burst as the switch's
key (a paste, a macro or scripted keys; typed keys only on a slow
link) still go to the old session's pane, where tmux sends them to the
new one; tmux's `$0` session IDs and
name patterns aren't there, nor `-E`, `-r`, `-Z`, `-c` or `-O`. Each
session's last window is kept across switches while trex runs, and
the last session starts empty when trex starts. `switch-client -T
key-table` sets the key table for the next key, as in tmux.

`join-pane` (`joinp`), from the prompt or a binding (tmux binds no key
to it), moves a pane next to another, in the same window or from
another, with one call to the server: `join-pane [-bhv] [-l size%] [-p
percentage] [-s src-pane] [-t dst-pane]`. `-s` is the pane moved (the
current pane without it: tmux takes the marked pane, which trex never
has, and with none marked the current one) and `-t` the pane it goes
beside (the current pane); they must differ (`source and target panes
must be different`). `-v` (the default) puts it below, `-h` to the right,
`-b` above or to the left instead; `-h` with `-v` is `-h`, as in tmux.
`-l 30%` or `-p 30` gives the moved pane 30% of the space (1% to 99%;
`-l` wins), else it gets half. A window the move empties closes. Where
it differs from tmux, as Rex does it: the moved pane takes the focus,
its new window becoming current, only if it was the focused pane of its
window (`join-pane -s :1` from window 0 moves window 1's focused pane,
which does), else the focus stays where it was, where tmux always
focuses it; and a zoomed destination window stays zoomed unless the
focus moves into it, where tmux unzooms it. A floating pane can't be
joined yet, as source or destination (`join-pane: floating panes are
not supported yet`). Not built: `-d` (keep the focus where it is: when
the moved pane had the focus, putting it back takes a second call),
`-f` (a full-width or full-height pane: not one call), `-l` in cells
(say `-l 30%`), and tmux's `move-pane`. `break-pane` (tmux's `prefix
!`) isn't there either, and `prefix !` is unbound, until Rex can move a
pane into a new window in one call.

`prefix C-`arrow moves the focused pane's border a cell that way and
`prefix M-`arrow five, and both repeat as tmux's do (`bind -r`: more
arrows within `repeat-time` need no prefix). They run `resize-pane
[-DLMRU] [-x width] [-y height] [-t target-pane] [adjustment]`
(`resizep`), which moves the border tmux moves: the pane's right (or
bottom) one, or its left (top) one for the last pane of its row
(column), by `adjustment` cells, 1 by default; of two directions, tmux's
first (`-L`, `-R`, `-U`, `-D`) counts, and a pane with no border that
way changes nothing, as in tmux. `-x` and `-y` (cells, or a percentage
of the window) move the same border so the pane gets that size. Presses
quicker than the server add up, and in a list the next command sees the
resize (`resize-pane -R 5 ; split-window`). A zoomed window is unzoomed
first, as in tmux; `-Z` zooms, as before. Where it differs from tmux:
the line stops where a side reaches its minimum, where tmux goes on to
shrink the panes beyond it; and the splits inside each side keep their
ratios, so the panes past a nested split share the change, where tmux
takes it from the pane next to the border (`-x` and `-y` included, so a
pane with a nested split beside it can end a cell off the size asked).
A floating pane isn't resized (`resize-pane: floating panes are not
supported yet`). `-M` is the mouse's border drag (below) and wins over the
other flags, as in tmux. Not built: `-T` (trimming the lines below the
cursor).

`prefix {` and `prefix }` swap the focused pane with the one before or
after it in pane order (the order `-t .+` counts, wrapping around), as
`swap-pane [-dDUZ] [-s src-pane] [-t dst-pane]` (`swapp`): `-U` and
`-D` take `-t`'s pane (the focused one by default) and its neighbour,
`-s` and `-t` name both (`-s` defaults to the focused pane: trex has no
marked pane), and the panes can be in different windows. Focus goes
where tmux puts it: with the pane for `-U` and `-D`, to the `-t` pane
for `-s`/`-t`; with `-d` the focused pane keeps focus if it is `-s`'s
(where it went), and if it is `-t`'s (as with `-U` and `-D`) the pane
that arrived in its place takes it; across windows the focused place
stays focused, with the pane that arrived there, and the current window
stays current. A zoomed window is unzoomed first, as in tmux, unless
`-Z`, which keeps the zoom on its pane; `-Z -d` ends the zoom, where
tmux zooms the pane now focused. A floating pane on either side isn't
swapped (`swap-pane: floating panes are not supported yet`). Not built:
`rotate-window` (`prefix C-o` and `M-o` are unbound): Rex's splits are
binary, and rotating its panes is a swap per pane, not one server call.

`move-window` (`movew`) and `swap-window` (`swapw`) reorder the
session's windows, `prefix .` prompting for where to move the current
one (tmux's `command-prompt -T target`). `move-window [-abdr] [-s
src-window] [-t dst-window]` moves the `-s` window (the current one) to
the `-t` window's place, one call to the server: Rex's windows have no
numbers of their own, only places in a row (see below), so `-t 0` puts
the window first and the windows from there on move up one, where tmux
refuses a number in use unless `-k` kills the window holding it (`-k`
is refused: `move-window -k: not supported in trex`). `-t` can name the
place by number or by any other window target (`-t logs`, `-t :$`); a
number past the last window puts it at the end, and one below
`base-index` at the start, where tmux gives it that number; without
`-t`, or with a session alone (`-t work:`), it goes to the end, as to
tmux's next free number. `-b` puts it just before the `-t` window (the
current one without `-t`), `-a` just after (`-b` wins, as in tmux).
As in tmux the moved window becomes the current one unless `-d`, and
`-r` (renumber) succeeds doing nothing, the windows being numbered
without gaps already. `swap-window [-d] [-s src-window] [-t
dst-window]` swaps two windows' places, and as in tmux the current
place stays current: if one of the two was the current window, the
other one is now, and with `-d` the `-s` window is. Rex has no swap,
so two windows side by side take one call and others two, the second
sent once the first is answered: if the second is refused, the first
has happened and only one of the two has moved. Moving a window to
another session can't be done (`can't find session`). The last window
(`-`) is followed by window, not number, so a move leaves it the same
window; but after a swap that involves the current window, the window
swapped away becomes the last one (tmux keeps the last window).

In `command-prompt`'s `-p` and `-I` fields, `#S` (the session's
name), `#W` (the window's name as the status line shows it), `#I` (its
index), `#P` (the pane's index) and `##` (a `#`) are expanded for the
prompt's pane when it opens; no other format is, and neither the
template nor what you type ever is. A name with a `,` stays one input,
as in tmux. The prompt opens at once even while commands wait for the
server, so `prefix ,` pressed while `new-window ; split-window` waits
shows the old window's name, and Enter on it unchanged gives that name
to the new window; and `prefix c`, `prefix ,` and Enter typed in one
burst, before the new window's reply, give the old window its shown
name as its own (so its automatic name stops; an empty name, `prefix ,`
with the prompt emptied or `rename-window ''`, gives it back), where
tmux renames the new window.

Bindings and options are set with tmux's commands, in a config file
(below) or at the prompt. `bind-key` (`bind`) binds a key in the
prefix table, `-n` the root table or `-T` any table, to a command list:
the words after the key, with `\;` between commands, or one quoted
command line; `-N` gives it a note for `prefix ?` and `-r` makes it
repeat (below). `unbind-key` (`unbind`) removes a binding, `-a` every
binding in the table. A bind whose commands can't all run in trex is
refused and the key keeps its binding, with the error pressing it would
show: an unknown command, a tmux command trex doesn't have (`not
supported in trex: choose-tree`), a flag trex doesn't take, `if-shell`
without `-F`, which would run a shell command (`if-shell without -F runs
a shell command: not supported in trex`; trex runs none), `send-keys`
without `-X` or `-M` (trex can't send keys yet) or with a copy-mode
command it doesn't have, `set-option` with an unknown option (without
`-q`) or a value its type doesn't take, an `if -F` condition that is
unterminated (where tmux takes it as false) or uses a format trex
doesn't have, or a `command-prompt` template that doesn't split, or
holds a command the answer doesn't reach that couldn't run, or names a
command (other than with the answer) that doesn't exist; what the answer
reaches is left to the answer (`command-prompt -p dir "select-pane
-%%"` binds). Every branch of an `if-shell` is checked, taken or not,
so a line is refused if any of them can't be parsed. A command line
typed at the prompt is checked the same way before any of it runs. As
tmux 3.8 does at its prompt and in a file, `bind c` with nothing after
the key changes nothing but the binding's `-N` note and `-r`; `bind c
\;` or `bind c ';'` is `syntax error` and changes nothing; and `bind c
''` or `bind c \; \;` binds `c` to nothing (dropping its note), which
swallows the key. A key bound in the root table works in copy mode too
when copy mode doesn't bind it (`bind -n M-Left select-pane -L`), as in
tmux; a key neither binds does nothing there. `split-window -c` and `new-window
-c` are accepted and ignored. Command names are judged against tmux's, so
tmux's aliases never run another trex command: `new` is tmux's
new-session, not supported, never new-window. `display-message`
(`display`) shows its text with `#S`, `#W`, `#I`, `#P` and `##` expanded
(other formats are shown as written), and with no text tmux's default
line as far as that goes: `[work] 0:one, current pane 0`.

Keys are written as in tmux: `C-a`, `M-x`, `^a` or `^A` (the same
key: Ctrl+a), `0x41` for a code point. `C-A` is Ctrl+Shift+a, as in
tmux, which a terminal without the kitty keyboard protocol can't send,
so `set -g prefix C-A` there leaves no prefix. trex names keys one way
everywhere, the status line, `prefix ?` and messages included: `C-a`,
however you wrote it.

`set-option` (`set`) and `set-window-option` (`setw`) take every option
tmux 3.8 has, with tmux's checks and errors (`invalid option: …`,
`bad value: …`; `-a`, `-u`, `-o`, `-q`, a flag with no value toggles;
`-F` only for a value without `#`); trex keeps one value of each,
whatever the scope flag, plus user options (`@name`). Those that do
something in trex: `prefix` and `prefix2` (`None` for no key; `set -g
prefix C-a` then `bind C-a send-prefix` works as in tmux, and
`send-prefix -2` sends `prefix2`), `repeat-time` and
`initial-repeat-time`, `display-time` (trex's default 3000; 0 until a
key), `word-separators`, `automatic-rename`, `set-clipboard` (`on`,
trex's default: programs' copies and copy mode's reach your terminal;
`external`, tmux's default: copy mode's only; `off`: neither) and
`set-titles` (unless `-title=false`), `base-index` and `pane-base-index`
(see targets below), `bell-action` (see bells below),
`display-panes-time`, `display-panes-colour` and
`display-panes-active-colour` (see `prefix q` below), and `mouse`, which turns the mouse on or off at
once (`set -g mouse` toggles; a gesture in progress ends as if the
pointer had left the terminal: the program gets its release, a
copy-mode drag stops where it was; `-mouse=false` keeps it off whatever
config files say, and `set -gu mouse` goes back to that), and the
status line's `status`, `status-position`, `status-style`, `status-bg`
and `status-fg`, and the borders' `pane-border-style`,
`pane-active-border-style` and `pane-border-indicators` (below). `mode-keys` takes only `vi` and `renumber-windows` only `on`;
another value is logged and ignored. A value trex refuses says why on the status line
(`mode-keys: trex has vi keys only`); the rest of tmux's options are
kept with no effect, silently. `show-options` (`show`) shows them as
tmux prints them, over the screen in `prefix ?`'s viewer: with `-g`
every option of the scope (`-s` server, `-w` window, else session and
the user options), without it only those set; `-v` the values alone; a
name for one option.

As in tmux, `set -g prefix` changes no binding: after `set -g prefix
C-a`, the default `C-b send-prefix` stays, so `C-a C-b` sends `C-a`, and
`C-a` pressed twice sends nothing until you `bind C-a send-prefix`.
`-prefix X` (`-prefix None` for none) stands in for tmux's default
instead: `X` pressed twice sends `X`, and a default binding on `X`, such
as `d`'s detach for `-prefix d`, is set aside; that binding follows a
later `set -g prefix` until you bind the key to something else or unbind it (a `-N` note or `-r` alone doesn't count). A prefix key
pressed while the prefix is pending, with nothing bound to it there,
keeps it pending, as in tmux: after `unbind C-b`, `C-b C-b c` makes a
window. The pending prefix shows the key pressed, the prefix or
`prefix2`.

Bindings and options set at the prompt last until trex ends; a config
file sets them at each start. `unbind -a`, or
`set -g prefix None` with no `prefix2`, leaves no key that reaches the
prompt, and so does a prefix a terminal without the kitty keyboard
protocol can't send as such: Ctrl+Shift+letter (`C-A`), `C-i` (it sends
Tab), `C-m` (Enter) or `C-[` (Escape), about which trex warns when the
prefix is set to one. Detach goes with the prompt: end trex from a
shell in another pane or terminal (`kill` its process; a `SIGTERM` or `SIGHUP` restores the
terminal) or close the terminal, then attach again (with `-f
/dev/null`, which reads nothing, if the config file did it).

### Config files

trex reads tmux's config syntax at startup, before it connects: each of
`~/.tmux.conf`, `$XDG_CONFIG_HOME/tmux/tmux.conf` and
`~/.config/tmux/tmux.conf` that exists, in that order, as tmux does,
then its own,
`$XDG_CONFIG_HOME/trex/trex.conf` or `~/.config/trex/trex.conf`, so
trex's file can change what tmux's did. Never the system's tmux file.
`-tmux-conf=false` skips tmux's files; `-f FILE` (repeatable) reads the
files named instead of all of these, and one that doesn't exist stops
trex; `-f /dev/null` reads nothing. Only a regular file is read (a FIFO,
a device or a socket is refused, never opened); a default file that
doesn't exist is passed over silently; one that is a directory,
unreadable or larger than 1 MiB is reported, and startup goes on. The
files run over the default bindings, and then `-prefix`, `-mouse` and
`-title`, if given, are applied over them. They keep winning over config
files later too: a file run by `source-file` that sets `prefix`, `mouse`
or `set-titles` against a flag given is skipped (`mouse: -mouse=false
was given`), while the same `set` at the prompt or from a key applies.
An explicit `-mouse=true` or `-title=true` counts as given too: a file's
`set -g mouse off` is then skipped.

The syntax is tmux's: one command per line or several joined with `;`,
`\` at a line's end to continue it (in single quotes and comments too),
`#` comments, single and double quotes (with `\ooo` octal escapes), `{
}` blocks (`bind x { split-window -h ; select-pane -L }`, over several
lines too, with `%if` and assignments inside), `~` and `$VAR` or
`${VAR}` (bare or in double quotes, never in single quotes),
`NAME=value` and `%hidden NAME=value`, which set trex's own variables
when they run (the environment it started with, overlaid; never passed
to panes, which trex can't do; never by a line only checked, bound or
`source-file -n`), and `%if`, `%elif`, `%else`, `%endif`, on their
own lines or on one, judged as the file is read with the formats
`if-shell -F` knows (but `#{@name}` and `#{client_tty}`, which aren't
known yet then) plus `#{==:a,b}`, `#{!=:a,b}`, `#{host}`,
`#{host_short}` and `#{server_host}` (trex's own: the label
of `-S LABEL` or `SESSION@LABEL`, as the host list spells it, or the host in
the address, empty for a socket's path); a `%if` with any other format (`#{version}`: trex is not
tmux) runs none of its branches, its `%else` included, and the status
line says so (`1 condition not understood`). The prompt expands `~` and
`$VAR` too, as tmux's does. `source-file` (`source`) reads more files: a
relative path is relative to trex's working directory, from a file too,
as tmux resolves it; a glob reads every match; `-q` passes over a
missing file, and with several paths a missing one is reported and the
others are read; `-n` only checks the file; files nest at most 50 deep,
as in tmux; a file already being read isn't read again inside itself;
and one load (the files read at startup, or one `source-file` from the
prompt or a key, with all they source) reads at most 200 files and runs
at most 20,000 commands, then stops, saying so.

What runs from a config file, at startup or through `source-file`
(from the prompt or a key too), and at any depth of `if-shell`, is only
`set-option`, `set-window-option`, `bind-key`, `unbind-key`,
`source-file`, `if-shell -F` and `display-message`: everything else is
skipped (`new-window: not run from a config file`). trex runs no shell
command, ever: plugins (tpm), `run-shell`, `if-shell "uname ..."` and
`#(...)` do nothing.

Errors work differently from tmux, on purpose. A file with an error in
its structure (an unterminated quote or `{`, an unbalanced `%if`, an
unknown `%directive`, an unreadable escape or `${`, `~user` for no such
user) runs none of its commands, as in tmux; but where tmux also runs
nothing of a file with an unknown command, a bad flag or too many
arguments, trex reports that line and carries on with the rest. Each
problem is reported as `file:line: message`: as an error if tmux would
refuse it too (an unknown command, a bad flag, a bad option or value, a
failed bind), or as skipped if only trex can't do it: a tmux command
trex doesn't have (`run-shell`, `rotate-window`...), a flag tmux takes and
trex doesn't (`resize-pane -T: not supported in trex`), a command given
to `new-window` or `split-window` (`trex runs no command given to it`),
`send-keys` with keys, a copy-mode command tmux has and trex doesn't,
`if-shell` without `-F` or with a format trex can't judge,
`source-file -F`, an option with no effect in trex or a value it
refuses, a `%if` it can't judge, and every command not in the list
above. trex doesn't judge what it doesn't run: a bad flag on a command
not run from a file (`new-window -Q`, `run-shell -Q x`) is skipped too,
and a style trex doesn't use (`set -g mode-style bogus`) is taken
unchecked. Unlike tmux, trex accepts a byte order mark (tmux refuses
one), CR LF line ends everywhere (tmux takes them on ordinary lines but
not after a `%if`, `%else` or `%endif`), a CR LF inside quotes as LF, and
a `\` before a CR LF as a continuation (tmux's isn't); an unterminated
quote is refused, where tmux takes the rest of the file into it; the
target tokens `{end}`, `{last}` and the others the manual lists are
taken unquoted, where tmux reads them as a `{ }` block; and `NAME=value`
inside a `{ }` block applies when the block runs (then seen by what runs
after it), where tmux applies it as the file is parsed. After startup, or a `source-file`, with errors or
conditions trex couldn't judge, the status line says how many (`config:
2 errors (C-a : show-messages)`; after the reload binding below,
`reloaded; config: ...`); skips alone say nothing. `show-messages`
(`showmsgs`) lists them all, a header line for each load (`loaded
~/.tmux.conf: 0 errors, 7 skipped`), newest last, wrapped to the
screen, the last 2,000 lines; they are in the log (`TREX_LOG`) too. To
reload, `source-file ~/.tmux.conf` at the prompt or bound to a key
(`bind r source-file ~/.tmux.conf \; display "reloaded"`); as in tmux, a
binding removed from the file stays bound until unbound.

Known limits: values expanded from variables appear in error messages
and in the log; the startup message lasts `display-time` like any
other.

What this changed at the prompt, and in a binding's command string, as
tmux parses them: `~` and `$VAR` expand (`'$VAR'` doesn't); `\101` is an
octal escape (and `\1` an error); `{ ... }` is a block (`bind x {
kill-pane }`), except the manual's target tokens (`{end}`, `{last}`,
`{up-of}`...), so `-t {logs}` is a block, not a window named `{logs}`
(write `-t logs`); a word starting `%` and a letter is a directive
(`display %x` is a syntax error); `NAME=value` sets a variable, as
tmux's prompt does; a `\` before a newline continues the line in single
quotes and comments too.

Prompt templates (`command-prompt`, `prefix ,` and `$`) put each answer
in so that, wherever a placeholder sits inside quotes or `{ }` blocks, at
any depth of the commands parsed again when they run (`if-shell`'s
commands, `bind-key`'s), the command that finally takes it gets the
answer as exactly one argument (or part of one), byte for byte, with
nothing in it expanded and no command added, and the answer can't change
which arguments are parsed again. A template where that can't be held
is refused, when bound or opened: a placeholder in a nested
`command-prompt`'s template (write it `\%%` in double quotes for the
inner prompt), in a `{ }` block given to a command that doesn't parse it
again, starting an argument of `if-shell` or `bind-key` where a flag,
the key or the condition is read (unless after `--`), ending a
`bind-key` word, or in a comment inside an argument parsed again (a
placeholder in a comment of the template itself is left alone, as tmux
leaves it: the comment is never run). A bare `%%` (outside quotes, not
nested) is a fragment of command line by design, as in tmux: the answer
`a ; kill-pane` runs both. Variables (`NAME=value`) are at most 1,000;
past that an assignment is an error.

A key bound with `-r` repeats, as in tmux: after it, the keys of its
table work without the prefix for `repeat-time` (500 ms), counted again
from each repeat (`initial-repeat-time`, if set, for the first). Any
other key ends the repeat and goes where it would with nothing pending:
to help or the prompt if one is open, a pane mode, the pane, or the
prefix again. The pending prefix shows meanwhile. The arrows' pane
selection repeats by default, as in tmux; `list-keys` shows a
repeatable binding's commands after `-r`.

`prefix ?` (`list-keys -N`) lists the key bindings with their
descriptions over the screen, the status line left showing: the prefix
table, copy mode's keys, the mouse bindings, then Rex's own bindings
from `init.lua`. `j`/`k`, the arrows, `C-n`/`C-p` and `C-e`/`C-y`
scroll a line; `Space`, `C-f`, `PgDn` and `PgUp` a page (and `C-b` up a
page, unless it is the prefix); `C-d`/`C-u` half a page; `g`/`G` (or Home/End) go to the top
and the bottom; the wheel scrolls five lines; `q`, Escape, `C-c` or
Enter close it. The prefix still works over it (`prefix :` replaces it
with the prompt). `list-keys` without `-N` shows each binding's
commands, and `list-keys -T TABLE` one table (`-T rex` for Rex's).

`prefix q` (`display-panes`) shows each pane's number over it, as in
tmux 3.8: in big digits where the pane is at least 7 rows high and wide
enough, otherwise as plain text, in `display-panes-active-colour` for
the focused pane and `display-panes-colour` for the others, with the
pane's size at its top right. Floating panes get theirs where they are
in front: a number is hidden where another floating pane covers it.
Typing a number (`0` to `9`, then `a` for 10, `b` for 11…) focuses that
pane, raising a floating one whose cursor is covered; clicking a pane
focuses it and raises it, as a click always does. Any other key, or a
paste, just closes it, and is not acted on. The prefix still works over
it, but a command that may change the view (a new window, another pane)
closes it, as does a switch to another window or session from anywhere,
so the next key goes to the new window. It closes by itself after
`display-panes-time` (1000 ms), or `-d` milliseconds (`-d 0`: until a
key); with `-N` keys do nothing. Unlike tmux, the borders keep their
look; in a zoomed window only the zoomed pane's number shows and only
its number works (tmux numbers every pane and unzooms to the one
chosen); the size is always `WxH` (`display-panes-format` has no
effect); of the colours, tmux's names (with `bright` and `theme`),
`colourN` and `#rrggbb` work, and only X11 colour names fall back to
the defaults; and `-s`, `-t`, `-k` and a template (tmux runs
`select-pane` by default, which is what trex does) are not supported.

Of Rex's own bindings, only a single key bound to a Lua function or to
an `init.lua` action (`rex.bind("f6", "my_action")`) fires through
trex: trex sends Rex every key it doesn't use itself, with
`client.key`, where those functions see it first, and for a key bound
to an action it runs the action instead, as Rex.app does. (trex sends ctrl+i,
ctrl+m and ctrl+[ as Tab, Enter and Escape to a program that hasn't
asked for the kitty keyboard protocol, as a legacy terminal would,
except when Rex binds the key to a function: then it goes as it is.) A key sequence
(`ctrl+b>c`) never fires, since trex sends keys one at a time, and nor
does a binding to a client action (`pane.split` and the like), which a
client such as Rex.app performs and trex doesn't, or to a block's
action (`com.superlogical.terminal.reset`). trex's prefix key
takes precedence over Rex's binding on it, which fires only when you
press the prefix twice (trex then sends the key on, or runs the action); any root table
binding takes precedence over Rex's, and while a pane is in copy mode
its keys never reach Rex. The help marks each Rex binding that can't
fire and why, and each one trex shadows is logged (`TREX_LOG`) when
trex fetches Rex's keymap: at attach, after a reconnect, and when Rex's
config changes (a `rex config reload` that changes nothing logs
nothing).

When an `init.lua` action asks a question with `rex.ui.input` or
`rex.ui.pick`, trex shows it, as Rex.app does; the first app to answer
wins, and the question closes everywhere else. A text question is the
status-line prompt, labelled with the action's name and the question's
title, holding its starting text (a hint shows faint while it is
empty): Enter answers, Escape cancels. A choice is a list over the
screen: `j`/`k`, the arrows and the pager keys of `prefix ?` move the
highlighted row, Enter answers with it, and `q` or Escape cancels; when
any number may be chosen, Space ticks a row and Enter answers with the
ticked ones; when your own text is allowed, the last row, `other…`,
opens the status-line prompt for it, where Escape cancels the whole
question. (The action gets a chosen item as its id, a string, and your
own text as a table with a `text` field, as Rex's protocol has it.)
The prefix waits while a question
is open, and one that comes while help or the prompt is open shows once
it closes. A question closes by itself when it times out or another
device answers or cancels it, and a message says which. Actions run
from a key in trex ask trex, as do those run some other way, such as
`rex do ACTION` in a pane or a binding in Rex.app; Rex doesn't let a
key bound to a Lua function ask at all.

The mouse is on, as with tmux's `mouse` option (on by default in tmux
3.8); `-mouse=false` leaves it to your terminal, and `set -g mouse
off` or `on` changes it at any time. A click on a pane, with
the left, right or middle button, focuses it, a click on a border
focuses the pane on its left or above it, dragging a border with the
left button resizes the panes on each side (`MouseDrag1Border`, bound
to `resize-pane -M` as in tmux; dragging where lines meet moves them
all), a click on a window's name in the status line switches to it, and
the wheel over the window list goes to the previous or next window: over
a window's name, as in tmux, and also over the spaces between names, the
`<` and `>` of a cut list and the blank after it, where tmux's wheel does
nothing (a cut list moves as the window changes, so the pointer often
ends up there). A click on those, or the wheel or a click on the session
name or the indicators, does nothing, except that a click on the pending
prefix's indicator cancels the prefix (as any click does) without
selecting anything. For bindings, the session name and the indicators
are the mouse locations `StatusLeft` and `StatusRight`, as tmux names
its status-left and status-right, and the rest of the window list's
columns is `StatusDefault`; so a binding on a `…StatusDefault` key
doesn't fire on the session name or the indicators.
While a prompt is open, the mouse does nothing.

A program receives mouse events only while it has mouse reporting on
(vim with `mouse=a`, htop, less with `--mouse`): then it gets its
clicks, drags and wheel, through Rex in its own encoding, and a click on
another pane focuses it and is passed on too, as in tmux. A program
with mouse reporting off gets nothing, the wheel included. trex doesn't even send such a click on,
because Rex would take a left click there for a selection of its own
and keep the left button from that terminal from then on. trex judges
by the newest output it has from the pane, so one case remains: a click
that lands in the instant a program turns mouse reporting off
(typically as it exits), before that output reaches trex, can still
disable the left button in that pane. That is the Rex server's doing,
and closing the pane is the only cure. A gesture
belongs to the pane where its first button went down, until every
button is up: a drag that leaves the pane, a button let go outside it
or a second button pressed elsewhere still reaches that program, at the
pane's edge (tmux drops those, and the program never hears the button
go up). If the terminal loses focus mid-gesture, or a button's release
never arrived, the program is sent the releases it is owed, and so it
is when trex ends with a button held. trex knows a release was lost
when motion comes with no button held, when that button is pressed
again, or, during a drag of a border or a floating pane, when a key is
pressed. With shift,
the left button reaches a program without the shift, because Rex keeps
shift+left for a selection of its own. Hover (motion with no button
held) works as in tmux 3.8: while a program in any pane of the window
shown asks for every motion (mode 1003), trex asks your terminal for it
too, and turns it off again when none does and when it leaves. Hover
goes to the program under the pointer, focused or not, if that program
asks for it and the pane is trex's (not one another client or nobody has
claimed), and to nobody over a border, the status line or a pane in
copy mode, or while a prompt or the pane numbers show. It focuses
nothing, never makes trex's window the session's, and never takes panes
from another client (see below).
Differences from tmux: tmux counts motion as use, so a hover there
resizes the window under `window-size latest`; a pane hidden by
another's zoom counts only if trex still has its screen; and a hover on
the cell of the last mouse event isn't sent again.
The wheel up over a pane whose program has mouse reporting off enters
copy mode there (without focusing it) and further notches scroll five
lines each, focusing it; scrolling back down to the bottom leaves copy
mode again, unless a selection was started. Over a program with mouse
reporting on, the wheel goes to the program, and over a full-screen
program without it (`less`, `man`) it does nothing, as in tmux. In copy
mode, however it was entered, the wheel scrolls, and a click only
focuses the pane. Dragging with the left button over a pane whose
program has mouse reporting off (or in copy mode) selects from where the
button went down, entering copy mode if need be, and letting go copies
the selection to your terminal's clipboard and leaves copy mode. These
are tmux's bindings, written with `if-shell -F` as tmux writes them,
but with quoted commands where tmux's use `{ }` blocks (`list-keys`
shows them so). trex's `if-shell` takes only `-F`, with conditions built
from `#{pane_in_mode}`, `#{alternate_on}`, `#{mouse_any_flag}`,
`#{||:…}`, `#{&&:…}`, `#{!:…}` and the other formats a `status-style`
may use (above); any other format makes it fail with an error naming
it, rather than quietly taking the other branch.

Differences from tmux: letting go of the button outside the pane (on
another pane or the status line) still copies and leaves, where tmux
keeps the selection, or acts on the pane under the pointer; while
dragging with the pointer outside the pane, the selection follows it
clamped to the pane's edges, where tmux ignores the motion; with the
pointer beyond the pane's top or bottom (on another pane, a border
or the status line) the selection keeps scrolling, a line every 50 ms,
where tmux stops (on the pane's top or bottom row it scrolls as tmux
does, a line when the pointer moves onto the row); the wheel (like
motion and releases) leaves a pending prefix pending, where tmux's wheel takes it, so a trackpad's
trailing scroll doesn't eat the prefix; and a mouse binding's command
list acts on the view as it was at the click, so one such as
`select-window -t = ; split-window` splits in the window that was
shown, not the one clicked. A dragged border moves when Rex's new view
comes back, so on a slow link it trails the pointer; the panes'
programs get their new sizes once, when you let go (tmux resizes them
as the border moves), the panes cut or padded until then; the lines a border
drag moves are those under and beside the press, kept for the whole
drag, where tmux picks them again at each motion; with three or more
panes in a row, an inner border dragged towards its neighbour stops
there, where tmux pushes the neighbour's border along too (Rex keeps
panes in a tree of two-way splits); when an outer border moves, the
panes inside the split beside it grow or shrink together, and come
back as they were when it is dragged back, where tmux takes cells from
the nearest pane only; and the drag stops if the window, its zoom,
its size or the session changes under it, or a prompt or the help
opens. Floating
panes are dragged too (see below). tmux's right-click menus and
middle-click paste don't exist in trex, and double and triple clicks (selecting a word or a
line) aren't there yet.

While trex runs, your terminal's own text selection needs a modifier
held, usually Shift, or Option in some macOS terminals. With the mouse
on and without the kitty keyboard protocol, alt+[ is delivered after
200 ms rather than 20 ms, because it is also how a mouse report begins,
and alt+[ followed by another key within that time is read as one
sequence; and for 200 ms after an Escape, a `[` typed is held until the
next key, in case it is the rest of a mouse report. If trex ends without
restoring the terminal (killed with SIGKILL, or a stop signal it
couldn't act on in 2 seconds because the terminal stopped reading), the
terminal keeps reporting the mouse until you run `reset`.

As in tmux, a message (an error, say) takes the whole status line until a
key is pressed or three seconds pass. The key that dismisses it still does
its normal job, and a paste dismisses it too, and so does a click or the
wheel; but a click or the wheel on the message itself only dismisses it. tmux's default is 0.75
seconds; trex shows a message for 3. A message covers a prompt on the
status line until it is dismissed. Messages are also written to the log
(`TREX_LOG`). On a narrow terminal the indicators at the right (the pending
prefix, "reconnecting…") are kept and the window list is cut. A window
list too long for its space shows the part around the current window,
with `<` and `>` where it goes on, as in tmux. Where the current
window's name can't fit between both marks, trex keeps its index at the
left and cuts the rest, the `*` included, where tmux would show the
middle of its name. The list stays put when an indicator appears,
moving only if the indicator would cover the current window; tmux
re-centres it. Control
characters in names and messages are shown as `^X`, and invalid bytes as
`�`.

Commands take tmux's `-t` targets (`select-window`, `rename-window`,
`last-pane`, `select-pane`, `kill-pane`, `kill-window`, `split-window`, `resize-pane`, `swap-pane`, `copy-mode`,
`send-keys -X`, `if-shell -F`, and `join-pane`'s, `move-window`'s and `swap-window`'s `-s` and `-t`), in the forms Rex's windows and panes can express. A window
target is `[session:]window`, split at the first `:`; a pane target is
`[session:]window.pane`, `.pane`, or a bare word, split at the last `.`
after the `:` (tmux splits at the first). `session` can be empty, or the
attached session's label or ID; the session's name alone isn't a window
target (`-t work` looks for a window called work: use `-t work:`).

| Form | Means | Examples |
| --- | --- | --- |
| empty | the current window or pane | `-t :`, `-t .` |
| digits | a window's index, as the status line shows it (or failing that its exact name); a pane's, in layout order then floating layers in the order they were made | `-t 2`, `-t :1.0`, `-t .1` |
| name | the window whose shown name is that, or begins with it if only one does | `-t logs`, `-t work:lo` |
| `=name` | that name exactly | `-t =logs` |
| `^` / `$` | the first / last window | `-t ^`, `-t :$` |
| `+` / `-`, `+N` / `-N` | the next / previous window or pane, or N on, wrapping | `-t +`, `-t .-2` |
| `!` | the last window, or the window's last pane (see above) | `-t :!`, `-t !`, `-t :.!` |

The long forms `{start}`, `{end}`, `{last}`, `{next}` and `{previous}` work too
(tmux reads them unquoted as a `{ }` block, so there they must be
quoted, `'{end}'`; trex takes them either way). As
in tmux, a lone `$` is a session ID (`can't find session: $`): the last
window is `:$`. A bare word is a pane of the current window if it can be
(`-t 1` is pane 1), else a window (its focused pane), except `{start}`,
`{end}`, other `{…}` words and `=name`, which never fall back to a window
(`{next}`, `{previous}` and `{last}` do, as `+`, `-` and `!`). Windows
are numbered by position from `base-index` (0 by default), with no
gaps, as in tmux with `renumber-windows on`: closing a window renumbers
the ones after it, so a number can name a different window than it
would in tmux; and changing `base-index` renumbers every window at once
(tmux keeps the existing windows' numbers and uses it for new ones).
Moving a window (`move-window -t 2`) shifts the windows between its old
and new places by one, and a number outside the windows moves it to the
end or the start (above). Panes
are numbered from `pane-base-index`, as in tmux. The status line, the
title, `#I`, `#P` and every target use these numbers; `prefix 0` to `9`
are `select-window -t :=0` to `:=9` whatever `base-index` is, as in tmux,
so with `base-index 1` `prefix 1` is the first window and `prefix 0`
finds none. Unlike tmux, digits never match the beginning of
a window's name, so a mistyped index can't pick another window: `-t 12`
with windows `a`, `b` and `123` is not found (tmux picks `123`), though a
window named `5` is still `-t 5` when there is no window 5. Offsets larger than the number of windows or
panes wrap around; numbers too large to read are not found (tmux takes
them as 0). A command from a prompt counts from the window and pane the
prompt was opened in, until a command that changes the view has run,
even if another client has switched windows since, and fails if that
pane has closed; but a prompt opened while a command list was still
waiting (see below) acts on the view as it is when its turn comes.
Errors are tmux's: `prefix 9` with no window 9 says `can't find window: 9`,
and `-t !` with no last window `can't find window: !`. Not
supported: `@`, `%` and `$` IDs, patterns such as `ed*`, `{marked}` and
`~`, `{left-of}` and the other position words, other sessions, and
window names with a `:`; a name with a `.` works only before a pane
(`-t a.b.0` is pane 0 of window `a.b`, but a bare or `:a.b` pane target
isn't that window). Unlike tmux, a target in another window often
switches to it, as Rex focuses the pane there: `select-pane -t`,
`last-pane -t`, `select-pane -l -t`, `split-window -t`, and `resize-pane -Z -t` on a pane that isn't its
window's focused one (zooming a window's focused pane leaves you where
you are). `resize-pane -Z -t` on a pane of a zoomed window that isn't
the focused one unzooms the window and focuses that pane, where tmux
unzooms and keeps the active pane.

Floating panes (Rex's floating layers, which trex makes with
`new-pane` and `break-pane -W`, and Rex.app and scripts make too) are
drawn over the window's panes, back to front, each in a single-line box in `pane-border-style` (in
`pane-active-border-style` while it holds the focused pane) with its focused pane's
label, or its first pane's, in the top edge. A layer smaller than 3x3
cells has no box and so no label; one that rounds to no cells isn't
drawn, nor is a minimized one. A floating pane works as a tiled one does:
it is a target (numbered after the layout's panes, in the order the
floating layers were made, so raising one never renumbers them),
`prefix o` and a click focus it (a click on its box too), the wheel and
drags go to the pane in front, and copy mode, zoom (`prefix z`: a
floating pane's zoom covers the window, in front of everything),
`kill-pane` and the pane's prompt work on it. `prefix %` and `prefix "`
split a floating pane inside its layer: the new pane joins the layer.
Killing a layer's last pane closes the layer. Focusing a block in a
minimized layer returns the layer to normal (Rex does this, so focus
never stays in a minimized layer); `prefix o` and the other `+` and `-`
targets pass a minimized float by, while `.N` still reaches it. trex sizes and claims floating panes
as it does tiled ones.

A click on a floating pane, or on its box, focuses it and brings its
layer to the front. Focus moved by trex itself (`select-pane`, `prefix
o`, `last-pane`, a `.N` target) that lands on a floating pane out of
sight, or with its cursor covered, raises that pane's layer too; focus
moved by another client doesn't. When the pane you type into can't be
seen all the same (what you type still goes to it, as Rex sends keys to
the focused block), the status line warns, ahead of everything else on
it (the session, the window list, the pending prefix, a message):
`focus: hidden pane` when no cell of the focused pane shows (a tiled
pane under a floating layer, a pane behind a zoom, in a minimized layer
or one too small to draw), and `focus: cursor hidden` when part of it
shows but not the cell its cursor is at (whether or not its program
shows its cursor). On a narrow row they shorten to `hidden!` or
`cursor!`, and at the limit `!`. trex then shows no cursor. In a
one-row terminal the status line is the only row, no pane shows, and
the warning says so. A pane's prompt (`command-prompt -P`, copy mode's
search) whose pane's last row is partly under a floating layer is drawn
on the status row instead.

Floating panes are made and moved with tmux 3.8's commands and keys
(`prefix *` is `new-pane`, `prefix g` the move table, `prefix @`
floats a tiled pane or tiles a floating one), with these
differences. A floating pane stays inside the window, as Rex keeps its
layers: a size or place that doesn't fit is refused, and a move by
`-U`, `-D`, `-L` or `-R` (or a box edge moved by `resize-pane`) stops at
the window's edge. `new-pane` runs no command given to it (it starts a
shell); `-T` names the pane. `break-pane` only floats a pane (`-W`), and
not a window's only tiled pane (so `prefix @` there does nothing).
`join-pane` from a floating pane tiles it again below (`-h`: beside)
the window's most recently focused tiled pane or `-t`'s, not where it
was before it floated. On a floating pane `resize-pane -U`, `-D`, `-L` and
`-R` move that edge of its box out, and only out (tmux takes a negative
adjustment to move it in): `-x` and `-y` shrink it. The move table has no menus
(`,` and `.`). `minimize-pane` is trex's own: it minimizes the pane's
floating layer, or brings a minimized one back raised and focused.

With the mouse, as tmux 3.8 binds it: dragging a floating pane's box by
an edge or a corner resizes it (the opposite edges stay), by its top
edge moves it; Alt and a drag anywhere on a floating pane moves it
(`M-MouseDrag1Pane`, `M-MouseDrag1Border`: `move-pane -M`; on a tiled
pane it does nothing, as in tmux); Control and a drag drags out a new
floating pane from the press to the pointer (`C-MouseDrag1Pane`:
`new-pane -M`); a floating pane's inner border resizes its split as a
tiled border does. The pane is raised and focused at the press. An Alt
or Control drag over a program that reports the mouse is trex's, as in
tmux 3.8, which binds the same keys: the program gets the press and the
release, not the drag. Unlike tmux, the pane stays inside the window,
and a box dragged past its least size (3x3, its box and one cell, as in
tmux) stays pinned there, where tmux pushes it along with the pointer.
The pane moves when Rex's new view comes back, as a tiled border does,
and its program gets its new size once, when you let go, as for a
border drag.

`pane-border-status` (off by default, as in tmux) puts tmux 3.8's status
line on each floating pane's box: `top-floating` and `top` on its top
edge, `bottom-floating` and `bottom` on its bottom edge, in place of
trex's label. As in tmux it shows the pane's number (reversed while it
is the focused pane) and title, and with the mouse on, the controls
`[t][z][x]` at its right end, cut from the left in a narrow box: a click
on `[t]` tiles the pane again (`join-pane`), on `[z]` zooms it
(`resize-pane -Z`), on `[x]` asks before killing it; the click does
nothing else (no focus, no drag, nothing to the program), as tmux binds
`MouseDown1Control7`, `8` and `9`. Unlike tmux: `[x]` asks on the status
line (`Kill pane 1? (y/n)`, `confirm-before`) instead of a menu at the
pointer; `top` and `bottom` give tiled panes no status line (trex says
so when they are set), so tiled panes have no `[f]` control; a
`pane-border-format` of your own isn't drawn (tmux's default is); a
layer with a split shows one line, for its focused pane or else its
first, and its controls act on that pane; the second control always
reads `[z]`, since trex draws floating panes over a zoomed tiled pane
(tmux hides them) and the control zooms the float; and `[t]` leaves the
focus where it was unless the pane had it, as `join-pane` does (tmux
focuses the pane). tmux 3.8 has no way to minimize a floating pane;
trex's `minimize-pane` has no control.

Two changes from before floating layers show in windows without them: a
pane's placeholder (`connecting…`, `error: …`) is cut to its pane's
width instead of running into the pane beside it, and the status line
warns (`focus: hidden pane`) when the focused pane isn't shown, as when
it is behind another pane's zoom, isn't in the window's layout, or the
terminal is one row high.

In a list typed at the prompt (`prefix :`) or run by a binding
(`a ; b`), each command waits for the server to show what the one before
it changed, so `new-window ; split-window` splits the new window. If a
command fails, the connection drops, or the server doesn't answer within
ten seconds (`commands not run (the server didn't answer)`; the command
it waited on may still take effect), the rest doesn't run. Keys you type
meanwhile are not held back, and go to whichever pane is focused at that
moment. The prompt (`prefix :`) and help (`prefix ?`) open at once and
take the keys typed next. Copy mode (`prefix [`) is entered at once on
the pane focused at that moment, and holds the keys only while that pane
stays focused: after `new-window ; split-window`, once the new split is
focused, keys go to it (tmux, which waits, enters copy mode on the new
pane). A binding that reaches a prompt or copy mode through `if-shell`
waits like any other, and keys typed meanwhile go to the pane. A binding
that changes the view, or a line entered at the prompt, takes its turn
behind the waiting list, acts on the view the list made, and is dropped
with it if the server doesn't answer. Two bindings pressed in quick
succession don't wait for each other: `prefix c` then `prefix %` before
the server answers splits the old window (tmux splits the new one), and
`prefix c` then `prefix &` `y` closes the old window; a key bound to
plain `kill-pane` pressed twice, or `prefix x` `y` twice, closes one
pane and says `can't find pane` (tmux closes two).

A paste (the terminal's bracketed paste) goes to the focused pane as
pasted text, never as keys, so a newline or the prefix key in it is just
text, and a pending prefix stays pending through it. A paste shows nothing
until it ends or pauses: if it stalls for half a second, what has arrived
is sent and the rest follows, so it arrives in pieces (each ending on a
character boundary). If the terminal's
end-of-paste marker is lost, typing is treated as pasted text until you
pause for 5 seconds. A paste larger than the server takes in one
message (64 KiB, or more if the server says so) is sent as consecutive
pastes. Invalid UTF-8 in a paste becomes `�`. A paste into a
prompt is typed up to its first line break or other control character
(a run of tabs becomes one space), and one is ignored in copy mode and by
a prompt that takes a single key.

trex asks a terminal that speaks the kitty keyboard protocol to report
the shifted key too, so a shifted key under ctrl or alt reaches a
program as a legacy terminal sends it: alt+> is ESC >, ctrl+_ 0x1f,
ctrl+@ NUL, ctrl+/ (shift+7 on a German keyboard) 0x1f. ctrl+shift and a
letter is sent as ctrl and the letter, so for such a program a Rex
binding on ctrl+a also fires for ctrl+shift+a; ctrl+alt+i is ESC Tab.
Other ctrl combinations go as before. For a key whose own character is
ASCII, the shifted character is the layout's (alt+shift+7 on a German
keyboard is ESC /); keys such as ß and é go as before. With ctrl, a key
that types a non-Latin letter acts as the key at that position on a US
keyboard (ctrl+с on a Russian keyboard is ctrl+c, and fires a `C-c`
binding, or the prefix `C-b`; with shift too, a legacy program gets
what it did before); a binding or `-prefix` on the key's own name
(`C-с`) still fires where nothing is bound to the US one. The prefix
is recognised by either name of the key, before any key table. A program
that asked for the protocol gets the key, its shifted key and the
base-layout key the terminal reported, except that lock modifiers and,
with super, the shifted key are left out, and that without a reported
base-layout key Rex reports one guessed from a US layout.

Terminals that speak the kitty keyboard protocol report every key,
Escape included, as an unambiguous sequence. Without it, which includes
running trex inside tmux, a bare Escape, alt+[ and alt+O take effect 20
ms late (alt+[ 200 ms with the mouse on: see above), because trex waits to tell them from the start of a key's escape
sequence; inside tmux, tmux's own wait adds to that (about 30 ms in all
with tmux's default). Escape followed by another key within that window
is read as alt and that key, and two Escapes as alt+Escape (which cancels
a prompt and clears a copy-mode selection, as Escape does). Once a
sequence has begun, trex waits up to 200 ms for the rest of it; a
sequence still incomplete then is discarded, and for a further 200 ms
the characters that could continue it (digits and punctuation, then one
letter) are discarded too. The rest of a terminal reply (a string such
as an OSC) is discarded up to its end however long it takes, unless
input stops for 5 seconds, and so is a reply longer than 4 KiB.
Discarded input is logged only when `TREX_LOG` is set.

Copy mode freezes the focused pane and lets you scroll back through its
history with tmux's default `copy-mode-vi` keys: `h` `j` `k` `l` and the
arrows, `w` `b` `e` (and `W` `B` `E`), `0` `^` `$`, `H` `M` `L`, `g` `G`,
`ctrl+u` `ctrl+d`, `ctrl+f` `ctrl+b` (`ctrl+b` is the prefix unless you
change it), `PgUp` `PgDn`, `ctrl+y` `ctrl+e` (or `K` `J`), `z`, `{` `}`, `P`
to hide the position, `r` to refresh from the pane, and `q` to leave. Copy
mode has vi keys only.

To copy, start a selection with `v` (or `Space`), `V` for whole lines, and
`ctrl+v` to switch between a rectangle and a normal selection; `o` jumps to
its other end and `Escape` clears it. `y` (or `Enter`, `ctrl+j`, `A`) copies
it to your terminal's clipboard and leaves copy mode; `D` copies from the
cursor to the end of the line and leaves too. With no selection, `Enter` and
`y` copy the highlighted search match under the cursor, if there is one. `v`
and `y` are the usual vi-style `tmux.conf` lines rather than tmux's defaults
(`v` toggles the rectangle there, and `y` is unbound). As in tmux, the
rectangle setting sticks: after `ctrl+v`, `v` starts rectangles until
`ctrl+v` again, `V`, or copy mode is left. The copied text is what tmux
copies: a line that wraps is joined, trailing blanks are dropped, and the
last newline is kept only when the selection ends past the end of its line
(`V` always does; so does a selection ending on the last character of a
wrapped row whose last cell is blank, as in tmux). There are two exceptions:
a tab copies as spaces, and where a wide character didn't fit at the end of
a row, the blank it left isn't copied (tmux copies it as a space, and a
newline when the selection ends just before it). The highlight shows exactly
what will be copied, which differs from tmux's in three cases: a rectangle
whose sides aren't its ends (`V` then `ctrl+v` and `h`, or one frozen by
`ctrl+y` and then moved), an upward selection from the first column, and a
selection ending below the view while the other end is past the last column.

The keys look like vim's but work as tmux's do: `v` a second time starts
the selection again at the cursor rather than ending it; `V` then `v` (or
`v` then `V`) starts a new selection rather than changing the old one;
`ctrl+v` with no selection only sets the rectangle setting; and `y` and
`Enter` leave copy mode even with nothing to copy, so in `yy` or `yw` the
second key goes to the program.

Copying uses OSC 52, so it works over ssh, but your terminal must allow it:
some terminals need OSC 52 clipboard access turned on in their settings.
Inside tmux, the outer tmux needs `set -s set-clipboard on`. A copy larger
than 768 KiB of text (1 MiB once encoded, the most an outer tmux takes) is
refused with a message saying how large it was, rather than cut short, and
the selection stays, as does copy mode.

A program in a pane that copies with OSC 52 (neovim's `"+y`, say, even over
ssh) sets your terminal's clipboard too, as tmux does with `set-clipboard
on`: trex forwards the copy, reading it from the Rex server when it is too
large to come with the event. Copies go to your terminal's default
selection, and when a program copies in quick succession only the newest is
sent, at most one every 100 ms. A program copy too large for OSC 52 is
skipped and logged, never shown. A copy made while trex is reconnecting,
or still being fetched when the connection dropped, is not fetched
afterwards. A program asking to read the clipboard gets no answer.

`/` and `?` search down and up, prompting on the pane's last row; `n` and
`N` repeat the search the same way or the other way, wrapping around. As
in tmux, a search with one of `^$*+()?[].\` is a regular expression and
any other is plain text, a search without capitals ignores case, matches
are highlighted (the one under the cursor in another color), and the
position shows the number of matches. The prompt edits with tmux's emacs
keys, and `Up` and `Down` recall earlier searches.

Some of tmux's search behaviour surprises people, and trex keeps it:
`foo|bar` and `a{2}` are plain-text searches, because `|` and `{` don't
make a pattern a regular expression; lines are searched padded to the
pane's width, so `$` matches only at the pane's right edge and `^$` never
matches. Where trex differs: an apostrophe in a search works (tmux's
default binding can't find one), a paste into the prompt stops at its
first line break or other control character, and Perl classes such as
`\b` and `\d` are available.

A match made only of the blanks at the end of a line isn't highlighted,
and in a pane too narrow for both, the match count is dropped before the
position. A search finds the base letter of an accented character written
as a letter and a combining mark (`e` in `é`), and POSIX classes such as
`[[:upper:]]` cover ASCII only. The prompt edits by character (grapheme
cluster), has no `C-v` or Tab completion, and a prompt on a pane's row is
cancelled when the pane is no longer shown.

Not there yet, and silently ignored when pressed: counts (`5k`), `f` `F` `t`
`T` `;` `,`, `:` (goto line), marks, `%`, `*` and `#`, incremental search,
paste buffers (`prefix ]`), double and triple clicks (nor is `send-keys -F`, nor are
the `select-word` and `stop-selection` commands). Known differences from
tmux: inside a full-screen program (the alternate screen) there is no shell
history to scroll into; tabs are stored as spaces, so column positions and
paragraph motion on tab-indented lines can differ, a search sees a tab as
spaces, and a copy has spaces where tmux copies a tab; `copy-pipe` and its
kin copy to the clipboard but don't run their command (it is logged and
ignored); a resize keeps the selection, where tmux clears it, except a
rectangle when the width changes (its columns would no longer mean what you
picked); searches are Go regular expressions rather than POSIX ones, so
there are no backreferences, `\<` and `\>` match a literal `<` and `>`, and
Perl classes such as `\d`, `\w` and `\s` work; an invalid one says `invalid
regex` where tmux says nothing; a search taking more than a second stops
with `search timed out`; and the last search isn't kept when copy mode is
left and entered again.

Panes follow the client used last, like tmux's `window-size latest`:
trex takes the panes it shows, so they take its size, when it attaches
and when you use it: typing or pasting into a pane, turning the wheel
over one (also to enter or scroll copy mode), clicking one (when that
focuses it or reaches its program; any click on a floating pane), dragging a border, a
floating pane (by its box, its split or with Alt) or Ctrl-dragging
out a new one, or running a trex
command that changes what is shown (from a key binding or the command
prompt): a window switch, such as `prefix n`, takes the window it
switches to at once, and a command the server carries out takes what
it shows once the server has done it. Commands that change nothing on the server, such as
`copy-mode` and `refresh-client`, take nothing, and nor do keys that a
mode such as copy mode handles (its wheel does). Until then a pane another client (such
as Rex.app) owns keeps that client's size, even when that client splits
it or switches window; a pane nobody owns takes trex's size without
being taken. One known limit: a key typed into a pane goes first to your
Rex configuration, whose Lua bindings may act on it, say by switching
windows; trex takes the panes it showed when you typed the key, and the
window that key leads to only at your next use. Of tmux's
`window-size` values trex has `latest` (the default) and `manual`; under
`manual` trex takes no panes, and only asks for those nobody owns when it
attaches, so another client's panes keep that client's size while it is
attached (when it leaves, they take yours). To take them back before
that, `set -g window-size latest`, then type a key.

While another client's size is smaller than trex's, trex draws the
window as tmux does: at that size in the top-left, with a border down
its right edge and along its bottom (joined to the borders between its
panes) and middle dots (`·`) outside it, the status line still full
width. As in tmux, a click on that border focuses the pane beside it
and a drag from where a line between panes meets it moves that line.
A click or drag that takes the window keeps it at the other client's
size until you let go, however long you hold the button still, so a
drag works in the window as drawn; then the window takes trex's size,
floating panes keeping their proportions.
Unlike tmux: a click or the wheel on the dots does nothing, where a
click there in tmux makes that client the latest (so the window takes
its size); the dots take `pane-border-style` (trex's grey while it is
unset), where tmux's stay `themelightgrey` whatever `pane-border-style`
is; and `fill-character` is accepted but not applied.
A window another client sized larger than trex's terminal is laid out
by its proportions in trex's terminal, each pane showing its top-left,
where tmux shows the part of the window around the active pane.

Hyperlinks (OSC 8) that programs print in a pane, such as those from
`ls --hyperlink`, are passed on to your terminal, in copy mode too, if
their scheme is `http` or `https`, `mailto` with no `?` (no subject,
body or other headers) and no encoded line break, or `file` with no host,
`localhost`, or this machine's name (or its first part, `host` for
`host.example.com`, but not `host.example.com` for `host`); any other link is shown as
plain text, so a program can't hand your terminal a link to an arbitrary
URL handler, nor a link to another machine's file, which your terminal
would open as the local file of that name. So links from `ls
--hyperlink` run on another machine, through ssh inside a pane, are not
clickable. A `file` link with a backslash anywhere, or with `//`, `%2F`
or `%5C` in its path (before any `?` or `#`), is plain text too, since
some programs read those as naming another machine.
trex drops a link's own parameters, its `id` among them, and gives each
link its own id, the same for every link to one URL in one pane, so your
terminal highlights them together. A URL longer than 2083 bytes (once
bytes outside printable ASCII are percent-encoded) is shown as plain
text, never cut short. On a screen with many links, or very long ones,
links can appear a few frames after the text does.

A window you haven't named is called after the program in the foreground
of its focused pane, as tmux's `automatic-rename` does: `0:zsh*` at a
prompt, `0:vim*` while vim runs, back to `0:zsh*` when it exits, in the
status line and the title alike, for every window of the session, shown
or not. The name is taken as tmux takes it, from the program's
`argv[0]`: leading `-` and spaces dropped, cut at the first space, then
the last part of the path. So a login shell is `zsh`, a Python script is
`python3` (run as `python3 x.py`, `./x.py`, or through
`#!/usr/bin/python3`), a `#!/bin/sh` script is `sh`, and `exec -a
fakename sleep` is `fakename`; a program whose path is too long for Rex
to report whole shows its file name. Until trex knows the name, the
pane's own name (`shell`) stands in. Names are filtered as titles are:
control, bidirectional and invisible characters are dropped. Where trex
differs from tmux: a program run by a relative path shows the last part
only (`mysleep`, `-dash`, where tmux shows `./mysleep`, `./-dash`); Rex
reports the command a wrapper runs, so `git log` shows `pager` and
`timeout 100 sleep 100` shows `sleep` (tmux: `git`, `timeout`), and
likewise `sudo`; and a pane in copy mode shows its program, not
`[tmux]`. As in tmux, a program that starts another without printing
anything may keep the old name until Rex next reports a change. Naming a
window (`prefix ,`, `rename-window`, `rex window rename`, or in Rex.app)
turns this off for that window, even with the name it already shows, as
in tmux; naming it `''` gives it back Rex's default name, and its
automatic name. Which windows are unnamed is a guess: Rex gives every
window a label, a default made from its ID (`Window d4de2287`), and
doesn't say which labels are defaults, so trex treats exactly that label
(`Window ` and the last 8 characters of the window's ID) as no name, and
a window you named that way yourself gets an automatic name too.
`setw -g automatic-rename off` turns automatic names off: an unnamed window is then called after its focused pane (`shell`).

trex sets your terminal's title, as tmux does with `set-titles on`, to
`<session>:<index>:<window> - "<pane title>"`: the session, the active
window's index and name as the status line shows them, and the title the
focused pane's program set (with OSC 0 or 2), left out while it has
none. The title follows window switches, focus changes, renames and the
program's own changes, at most once every 100 ms; copy mode and prompts
leave it alone. Control and invisible characters (bidirectional
overrides among them) are dropped, and it is cut at 256 bytes. trex saves
your terminal's title on its title stack when it first sets one and puts
it back when it leaves; if your terminal has no title stack, the title
stays as trex last set it. So does a title after a forced exit (a stuck
trex ending itself after a stop signal). A pane's terminal in Rex has no
title stack, so with trex running inside a pane, the outer title quotes
the inner trex's title as the pane's, and keeps showing the inner trex's
last title after it exits. `-title=false` leaves your terminal's
title alone, as tmux does by default (its `set-titles` is off).

A bell in a pane in another window marks that window in the status line
(`1:vim!`, reversed) until you switch to it, as in tmux; on the last
window the `!` comes before its `-` (`1:vim!-`). Which bells ring your
terminal is `bell-action`'s, as in tmux: with `any` (the default) a
bell from any pane of any window, with `current` one from the window
you are looking at, with `other` one from another window, with `none`
none; the `!` marks are made whatever it says, as tmux's are. A bell
rings at most once every 500 ms; one sooner is dropped. A bell that comes
just as windows are created or switched can be misplaced: until trex
has the new view, a bell from a new window is ignored (it neither rings
nor marks), and the `!` of one just after you switch is judged against
the window you left. tmux's activity marker (`#`) isn't shown: the
Rex server tells clients of bells but not of output in panes they don't
show.

### Tracing

`TREX_TRACE=PATH` appends a timing trace to PATH (created mode 0600):
one line per input read, request sent and answered, stream message,
frame deferred and frame drawn, with nanosecond timestamps, for
measuring where the time between a key and its echo goes. It records
counts, durations and kinds only, never what you type, paste or see.
But it does record when each input was read and how many bytes it
was, so it reveals typing rhythm and lengths (of a password typed into
a pane, say): treat the file as sensitive. If PATH can't be opened,
trex runs untraced, saying so only in the log (`TREX_LOG`). The format
is described at the top of `internal/client/trace.go`.

## How it works

| Piece | tmux equivalent | What it does |
| --- | --- | --- |
| `internal/rex` | `client.c`, `proc.c` | Control WebSocket (`rex.control.v1`) and per-pane data streams (`rex.data.terminal.v1`) over the server's unix socket |
| `internal/pane` | `input.c`, `screen.c`, `grid.c` | Restores the stream's Ghostty snapshot, then feeds VT output to libghostty and applies Rex's in-band messages |
| `internal/layout` | `layout.c` (read side) | Turns Rex's fractional split tree into cell rectangles with one-cell borders |
| `internal/render` | `screen-redraw.c`, `tty.c` | Composites panes, borders, and status into a frame; writes only changed cells, with their hyperlinks, inside synchronized output |
| `internal/input` | `tty-keys.c` | Frames the bytes read from the terminal into whole sequences (reassembling ones split across reads, telling Escape from a sequence's start, collecting bracketed pastes) and decodes them into key, paste, mouse and focus events |
| `internal/keys` | `key-string.c` | Turns decoded keys into Rex key events (W3C key codes, US layout), and names and parses keys in tmux's spelling and Rex's keymap spelling |
| `internal/command` | `cmd-parse.y`, `arguments.c`, `cmd.c`, `key-bindings.c` | Parses tmux command syntax and flags, looks up commands by name, alias, or prefix, fills in command-prompt templates, and holds the key tables |
| `internal/lineedit` | `prompt.c`, `prompt-history.c` | The prompt's line editor (tmux's emacs keys) and its history |
| `internal/status` | `status.c` | Draws the status line from a model of the session and its windows |
| `internal/copymode` | `window-copy.c`, `grid-reader.c` | Copy mode's cursor motion, scrolling, search, selection, and the text a copy copies, over a frozen grid, run by tmux's copy-mode command names |
| `internal/client` | `server-client.c`, `cmd-queue.c`, `cmd-find.c`, `cmd-*.c`, `status.c` | The single-owner event loop, with posted callbacks, timers, and requests; trex's commands (`commands_*.go`), their targets, and default bindings; the client overlay and per-pane modes; the prompt and `command-prompt`; key help (`list-keys`) and Rex's keymap; copy mode over a clone of the pane's terminal; passing programs' clipboard copies, the title and bells to the outer terminal between frames; windows' automatic names |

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

Connecting to a remote server directly (over Tailscale), images, and a
session picker.
