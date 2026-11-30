package options

// trexOptions are the options trex supports: what it does with them is
// in internal/client (options.go there). dflt, if set, is trex's default
// where it differs from tmux's; refuse says why trex can't take a value.
var trexOptions = map[string]struct {
	dflt   string
	refuse func(string) string
}{
	"prefix":              {},
	"prefix2":             {},
	"repeat-time":         {},
	"initial-repeat-time": {},
	// trex shows messages longer than tmux's 750 ms.
	"display-time":     {dflt: "3000"},
	"word-separators":  {},
	"automatic-rename": {},
	// trex forwards programs' copies (#30), as tmux does with on; tmux's
	// default is external.
	"set-clipboard": {dflt: "on"},
	"mode-keys": {dflt: "vi", refuse: func(v string) string {
		if v != "vi" {
			return "trex has vi keys only"
		}
		return ""
	}},
	"renumber-windows": {dflt: "on", refuse: func(v string) string {
		if v != "on" {
			return "trex always numbers windows by position"
		}
		return ""
	}},
	// trex sets the outer terminal's title (#31); -title, if given, wins
	// over config files.
	"set-titles": {dflt: "on"},
	// The mouse turns on or off at once; -mouse, if given, wins over
	// config files (a file's set -g mouse is skipped), not over the
	// prompt or a key.
	"mouse": {},
	// Windows are numbered densely by position from base-index, panes
	// from pane-base-index (internal/client/index.go).
	"base-index":      {},
	"pane-base-index": {},
	// Which bells ring the outer terminal (internal/client's bellRings).
	"bell-action": {},
	// The status line (internal/client/statusopts.go): on or off (2 to 5
	// count as on), top or bottom, and the row's colours.
	"status":          {},
	"status-position": {},
	"status-style":    {},
	"status-bg":       {},
	"status-fg":       {},
	// The borders' styles (internal/client/draw.go, frameBorders).
	"pane-border-style":        {},
	"pane-active-border-style": {},
	// Which border cells are the active pane's (internal/layout's
	// ActiveBorder): colour and both split the line between two panes
	// in halves.
	// TODO: arrows and both don't draw tmux's arrow markers.
	"pane-border-indicators": {},
	// Floating panes' status lines and their controls
	// (internal/client/floatctl.go).
	// TODO: top and bottom don't give tiled panes theirs.
	"pane-border-status": {},
	// Whose size panes take (internal/client's claimMode): latest, or
	// manual, where trex takes no panes; not largest or smallest.
	// TODO: a value tmux doesn't have gets the same refusal, where tmux
	// says "unknown value: bogus" (the generated table types window-size
	// as a string, not a choice). Repro: set -g window-size bogus.
	// TODO: set -a appends after the refusal check, so it stores a value
	// that is neither, which claimMode reads as latest. Repro:
	// set -ga window-size manual, then show -g window-size (latestmanual).
	"window-size": {refuse: func(v string) string {
		if v != "latest" && v != "manual" {
			return v + " is not supported in trex"
		}
		return ""
	}},
	// display-panes (internal/client/displaypanes.go).
	"display-panes-time":          {},
	"display-panes-colour":        {},
	"display-panes-active-colour": {},
}
