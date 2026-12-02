package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/RESPRiT/trex/internal/hosts"
	"github.com/RESPRiT/trex/internal/rex"
)

// hostsSetup is this machine's server, with a session labelled like a
// SESSION@HOST, and a host list of: devbox, another server; self and
// mirror, this one (by host_id in the list, and by its server.status);
// dead, which doesn't answer.
func hostsSetup(t *testing.T) (local, devbox *fakeRex) {
	local = newFakeRex(t, "here")
	devbox = newFakeRex(t, "there")
	local.hostID, devbox.hostID = "id-local", "id-devbox"
	local.sessions = []rex.SessionInfo{{Label: "work", SessionID: "s1"}, {Label: "a@devbox", SessionID: "s2"}}
	devbox.sessions = []rex.SessionInfo{{Label: "build", SessionID: "s3"}, {Label: "", SessionID: "s4"}}
	local.hosts = []hosts.Host{
		{Label: "dead", Endpoints: []string{"unix:///nonexistent/s"}},
		{Label: "devbox", Endpoints: []string{"unix://" + devbox.socket}},
		{Label: "mirror", Endpoints: []string{local.socket}},
		{Label: "self", Endpoints: []string{"unix:///nonexistent/s"}, HostID: "id-local"},
	}
	return local, devbox
}

func TestLsHosts(t *testing.T) {
	local, _ := hostsSetup(t)
	out, errOut, code := runLocal(t, local.socket, "-", "ls")
	want := "LABEL         ID\nwork          s1\na@devbox      s2\nbuild@devbox  s3\n@devbox       s4\n@dead         unreachable\n"
	if out != want || code != 0 || !strings.HasPrefix(errOut, "trex: dead: /nonexistent/s: ") || strings.Count(errOut, "\n") != 1 {
		t.Errorf("stdout\n%s\nstderr %q, status %d", out, errOut, code)
	}
	// -l, or -S, is the one server's.
	for _, args := range []string{"ls -l", "-S " + local.socket + " ls"} {
		out, errOut, code = runLocal(t, local.socket, "-", args)
		if want := "LABEL     ID\nwork      s1\na@devbox  s2\n"; out != want || errOut != "" || code != 0 {
			t.Errorf("%s: stdout\n%s\nstderr %q, status %d", args, out, errOut, code)
		}
	}
	if _, _, code = runLocal(t, local.socket, "-", "ls -x"); code != 2 {
		t.Errorf("ls -x: status %d", code)
	}
}

// attach SESSION@HOST attaches on HOST, unless this server has a session
// labelled SESSION@HOST. The nesting check, against the server attached
// to, shows which it is.
func TestAttachAtHost(t *testing.T) {
	local, devbox := hostsSetup(t)
	for _, tc := range []struct {
		args, block string
		on          *fakeRex
	}{
		{"attach build@devbox", "there", devbox},
		{"a @devbox", "there", devbox},
		{"attach a@devbox", "here", local},
		{"attach build@DevBox", "there", devbox},
	} {
		_, errOut, code := runLocal(t, local.socket, tc.block, tc.args)
		if errOut != nestedLine || code != 1 || !slices.Contains(tc.on.calls(), "target.resolve") {
			t.Errorf("%s: stderr %q, status %d", tc.args, errOut, code)
		}
		local.mu.Lock()
		local.methods = nil
		local.mu.Unlock()
		devbox.mu.Lock()
		devbox.methods = nil
		devbox.mu.Unlock()
	}
	// With -S, the target is that server's session.
	_, errOut, code := runLocal(t, local.socket, "-", "-S "+local.socket+" attach build@devbox")
	if errOut != "trex: no session matches \"build@devbox\"\n" || code != 1 {
		t.Errorf("-S: stderr %q, status %d", errOut, code)
	}
}

func TestRows(t *testing.T) {
	got := rows([]rex.SessionInfo{{Label: "w", SessionID: "1"}}, []remote{
		{host: "a", err: errUnreachable},
		{host: "b", sessions: []rex.SessionInfo{{Label: "x", SessionID: "2"}}},
		{host: "c", self: true},
	})
	want := [][2]string{{"w", "1"}, {"x@b", "2"}, {"@a", "unreachable"}}
	if !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
}
