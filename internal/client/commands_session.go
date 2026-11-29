package client

import (
	"errors"
	"fmt"
	"strings"

	"github.com/RESPRiT/trex/internal/command"
)

func init() {
	commands.Register(command.Spec{Name: "rename-session", Alias: "rename", Flags: "t:", MinArgs: 1, MaxArgs: 1,
		Usage: "[-t target-session] new-name", ViewChanging: true}, cmdRenameSession)
	commands.Register(command.Spec{Name: "kill-session", Flags: "t:", Usage: "[-t target-session]"}, cmdKillSession)

	bindDefault("prefix", "$", `command-prompt -I "#S" "rename-session -- '%%'"`, "Rename current session")
}

// errEmptySessionName refuses a session name that is empty once the
// server trims it, which would give the session a name Rex generates
// (tmux refuses an empty name: "invalid session").
var errEmptySessionName = errors.New("rename-session: name is empty")

// cmdRenameSession sets the attached session's label with
// session.set_label. -t, if given, must name that session
// (sessionTarget); trex is attached to one session. As in tmux, each :
// and . in the name becomes _, so the name can't break a target's
// session part. The server trims whitespace from both ends, so a name
// that is only whitespace (as the server judges it: Unicode's, as
// strings.TrimSpace) is refused here, without a call, as tmux refuses
// an empty name. A name past 128 characters or holding a control
// character is refused by the server (labelRefusalText). Rex lets two
// sessions share a label, which tmux doesn't.
func cmdRenameSession(x *Ctx, a *command.Args) error {
	if t, ok := a.Get('t'); ok {
		if err := x.sessionTarget(t); err != nil {
			return err
		}
	}
	name := a.Positional[0]
	if strings.TrimSpace(name) == "" {
		return errEmptySessionName
	}
	name = strings.NewReplacer(":", "_", ".", "_").Replace(name)
	x.goView("session.set_label", map[string]any{"session_id": x.c.session, "label": name})
	return nil
}

// sessionTarget checks that t, a target-session, names the attached
// session: whole, by its label or full ID (checkSession), so a label
// set outside trex that holds a : still matches; or failing that, for
// a t holding a :, the part before its first :, as tmux takes work:,
// work:0 or work:0.0 for the session work. As elsewhere in trex's
// targets, no prefix or = match.
func (x *Ctx) sessionTarget(t string) error {
	e := x.targetEnv()
	err := e.checkSession(t)
	if err == nil {
		return nil
	}
	if s, _, ok := strings.Cut(t, ":"); ok {
		return e.checkSession(s)
	}
	return err
}

// cmdKillSession destroys the attached session with session.destroy,
// closing every window and pane in it; -t, if given, must name that
// session (sessionTarget). Every client attached is detached, this one
// included, which then exits with [exited], as tmux's does: once the
// reply says the session is gone, or at its session_destroyed, whichever
// comes first (sessionGone). A refusal shows as any command's does. It
// isn't ViewChanging: no view follows, and nothing waits for one.
func cmdKillSession(x *Ctx, a *command.Args) error {
	if t, ok := a.Get('t'); ok {
		if err := x.sessionTarget(t); err != nil {
			return err
		}
	}
	c := x.c
	// TODO: typed as its own key while a switch is in flight (switch.go),
	// it destroys the session on screen when pressed, where tmux, which
	// has switched already, kills the new one. The same class as the
	// keys-in-flight TODO at switchTo.
	request(c, "session.destroy", map[string]any{"session_id": c.session}, func(_ struct{}, err error) {
		if err != nil {
			x.onErr(fmt.Errorf("kill-session: %w", err))
			return
		}
		if c.quit == nil {
			c.sessionGone()
		}
	})
	return nil
}
