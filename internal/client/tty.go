package client

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// ttyPath is the path of the terminal f is open on, as tmux's client_tty
// names a client's (/dev/ttys003, /dev/pts/4), or "" if f is no terminal
// or its path can't be found. On Linux /proc says it; elsewhere it is the
// character device under /dev (or /dev/pts) with f's device number,
// looked for once, at attach.
func ttyPath(f *os.File) string {
	if f == nil {
		return ""
	}
	fi, err := f.Stat()
	if err != nil || fi.Mode()&os.ModeCharDevice == 0 {
		return ""
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return ""
	}
	// TODO: /dev/null is a character device too: on Linux a stdin on it
	// gives /dev/null here (attach needs a terminal, so only in theory).
	if p, err := os.Readlink("/proc/self/fd/" + strconv.Itoa(int(f.Fd()))); err == nil && strings.HasPrefix(p, "/dev/") {
		return p
	}
	rdev := uint64(st.Rdev)
	for _, dir := range []string{"/dev", "/dev/pts"} {
		ents, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range ents {
			if e.Type()&os.ModeCharDevice == 0 || dir == "/dev" && !strings.HasPrefix(e.Name(), "tty") {
				continue
			}
			p := filepath.Join(dir, e.Name())
			var ds syscall.Stat_t
			if syscall.Stat(p, &ds) == nil && uint64(ds.Rdev) == rdev {
				return p
			}
		}
	}
	return ""
}
