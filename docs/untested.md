# Untested edge cases

Edge cases deliberately left untested, grouped by package or feature, each with why it wasn't tested.

## Borders and resizing (internal/layout, setSplitRatio)

- setSplitRatio and shiftSplit driven from trex against a live server: only a probe copy of the one-call-out logic and the layout helpers were run live; the client code ran against the fake server.
- A corner drag's lines when the outer line's call is refused: the fake refuses only malformed calls, and a refusal of one line of a set needs a server-side conflict to provoke.
- Resizing a floating layer's splits through Border: Compute lays out only the tiled layer; the server-side call was probed live, the layout side waits for #38.
- Views without split IDs on a real server: current servers always send split_id (API revision 24); only the fake and unit tests cover the fallback by blocks.
- tmux's re-picking of the dragged lines at every motion: not emulated; the set is fixed at the press (FindBorders), so only the first motion matches tmux exactly.

## Joining panes

- `join-pane` into a zoomed window from a pane that wasn't its window's focused one (the server keeps the zoom and the moved pane is hidden behind it, probed live): the fake mirrors it, but no test asserts it, as trex only shows the server's view.
- The server refusing a move (`conflict` when the destination window is full, `not_found` for a pane closed between the view and the call): shown by the shared refusal path, which other commands' tests cover.
- `join-pane -s =` or `-t =` from a mouse binding: no default binding runs it, and the mouse target is the same `PaneArg` path `select-pane -t =` tests.
- `join-pane` from a prompt whose pane has closed since it opened: the shared `errCtxPaneClosed` path, tested for other commands.
- A source or destination that turns floating between the view and the call: the server would move it; too narrow a race to stage on the fake.
