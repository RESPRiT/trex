package client

import (
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/RESPRiT/trex/internal/command"
)

func init() {
	commands.Register(command.Spec{Name: "display-message", Alias: "display", Flags: "aCIjlNpvc:d:F:t:", MaxArgs: 1,
		Usage: "[-aCIjlNpv] [-c target-client] [-d delay] [-F format] [-t target-pane] [message]", Config: true}, cmdDisplayMessage)
}

// displayDefault is tmux's default display-message line, reduced to the
// formats trex expands (expandFormats).
const displayDefault = "[#S] #I:#W, current pane #P"

// cmdDisplayMessage shows its message in the status line, as tmux's
// display-message does (for display-time, or -d's milliseconds; 0 until a
// key is pressed), with the short formats expandFormats knows (#S, #W,
// #I, #P, ##) expanded for -t's pane or the current one (looked up only
// for text with a #, so plain text never fails on a pane); -l shows it as
// written. Other formats (#{session_name}, #[fg=red]) stay as written,
// and are logged. With no message (and no -F, which stands in for it),
// it shows tmux's default line as far as trex can expand it. The other
// flags are accepted and change nothing: -p, which prints to a command
// client, has none to print to here.
func cmdDisplayMessage(x *Ctx, a *command.Args) error {
	msg := displayDefault
	if len(a.Positional) > 0 {
		msg = a.Positional[0]
	} else if f, ok := a.Get('F'); ok {
		msg = f
	}
	if !a.Has('l') && strings.Contains(msg, "#") {
		block, err := x.Pane(a)
		if err != nil {
			return err
		}
		msg = x.c.expandFormats(msg, block)
		if strings.Contains(msg, "#{") || strings.Contains(msg, "#[") || strings.Contains(msg, "#(") {
			log.Printf("display-message: formats trex doesn't expand shown as written: %q", msg)
		}
	}
	if msg == "" {
		return nil
	}
	if d, ok := a.Get('d'); ok {
		ms, err := strconv.ParseUint(d, 10, 31)
		if err != nil {
			return fmt.Errorf("invalid delay: %s", d)
		}
		x.c.flashFor(msg, time.Duration(ms)*time.Millisecond)
		return nil
	}
	x.c.flash(msg)
	return nil
}
