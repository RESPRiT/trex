# Untested edge cases

Edge cases deliberately left untested, grouped by package or feature, each with why it wasn't tested.

## Borders and resizing (internal/layout, setSplitRatio)

- setSplitRatio and shiftSplit driven from trex against a live server: only a probe copy of the one-call-out logic and the layout helpers were run live; the client code ran against the fake server.
- A corner drag's lines when the outer line's call is refused: the fake refuses only malformed calls, and a refusal of one line of a set needs a server-side conflict to provoke.
- Resizing a floating layer's splits through Border: Compute lays out only the tiled layer; the server-side call was probed live, the layout side waits for #38.
- Views without split IDs on a real server: current servers always send split_id (API revision 24); only the fake and unit tests cover the fallback by blocks.
- tmux's re-picking of the dragged lines at every motion: not emulated; the set is fixed at the press (FindBorders), so only the first motion matches tmux exactly.
