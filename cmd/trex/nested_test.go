package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/coder/websocket"

	"github.com/RESPRiT/trex/internal/hosts"
	"github.com/RESPRiT/trex/internal/rex"
)

// fakeRex is a Rex server on a unix socket with just enough of the
// control connection for trex's main before it attaches: the hello,
// target.resolve for $REX_BLOCK, session.list and session.create (which
// fails, so trex never gets as far as attaching). It records the methods
// called, in order.
type fakeRex struct {
	socket string
	// blocks are the block IDs the server holds.
	blocks []string

	mu sync.Mutex
	// sessions, hosts and hostID answer session.list, hosts.list and
	// server.status.
	sessions []rex.SessionInfo
	hosts    []hosts.Host
	hostID   string
	// resolveErr, if set, is the error code target.resolve fails with.
	resolveErr string
	methods    []string
	queries    [][]string
}

func newFakeRex(t *testing.T, blocks ...string) *fakeRex {
	t.Helper()
	dir, err := os.MkdirTemp("", "trex")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	f := &fakeRex{socket: filepath.Join(dir, "s.sock"), blocks: blocks}
	ln, err := net.Listen("unix", f.socket)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/control", f.control)
	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return f
}

// reset forgets the methods called.
func (f *fakeRex) reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.methods = nil
}

func (f *fakeRex) calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.methods)
}

func (f *fakeRex) control(w http.ResponseWriter, r *http.Request) {
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"rex.control.v1"}})
	if err != nil {
		return
	}
	defer c.CloseNow()
	ctx := context.Background()
	if _, _, err := c.Read(ctx); err != nil { // the hello
		return
	}
	welcome, _ := json.Marshal(map[string]any{"type": "welcome", "protocol": "rex.control.v1", "api_revision": rex.APIRevision})
	if c.Write(ctx, websocket.MessageText, welcome) != nil {
		return
	}
	for {
		_, data, err := c.Read(ctx)
		if err != nil {
			return
		}
		var req struct {
			ID      string `json:"id"`
			Method  string `json:"method"`
			Payload struct {
				Kinds   []string `json:"kinds"`
				Queries []string `json:"queries"`
			} `json:"payload"`
		}
		json.Unmarshal(data, &req)
		f.mu.Lock()
		f.methods = append(f.methods, req.Method)
		f.mu.Unlock()
		resp := map[string]any{"type": "response", "id": req.ID}
		fail := func(code string) {
			resp["error"] = map[string]any{"code": code, "message": code + " here", "status": 500}
		}
		switch req.Method {
		case "target.resolve":
			f.mu.Lock()
			f.queries = append(f.queries, append(slices.Clone(req.Payload.Kinds), req.Payload.Queries...))
			resolveErr := f.resolveErr
			f.mu.Unlock()
			if resolveErr != "" {
				fail(resolveErr)
				break
			}
			var results []map[string]any
			for _, q := range req.Payload.Queries {
				if slices.Contains(f.blocks, q) {
					results = append(results, map[string]any{"query": q, "status": "resolved",
						"target": map[string]any{"kind": "session", "session_id": "session:1", "label": "work"}})
				} else {
					results = append(results, map[string]any{"query": q, "status": "not_found"})
				}
			}
			resp["payload"] = map[string]any{"results": results}
		case "session.list":
			f.mu.Lock()
			resp["payload"] = map[string]any{"sessions": append([]rex.SessionInfo{}, f.sessions...)}
			f.mu.Unlock()
		case "hosts.list":
			f.mu.Lock()
			resp["payload"] = map[string]any{"hosts": append([]hosts.Host{}, f.hosts...), "hash": "x"}
			f.mu.Unlock()
		case "server.status":
			f.mu.Lock()
			resp["payload"] = map[string]any{"host_id": f.hostID}
			f.mu.Unlock()
		default:
			fail("conflict")
		}
		b, _ := json.Marshal(resp)
		if c.Write(ctx, websocket.MessageText, b) != nil {
			return
		}
	}
}

// runMain runs trex's main in a subprocess against socket, with
// $REX_BLOCK set to block (unset if it is "-"), and returns its stdout,
// stderr and exit status.
func runMain(t *testing.T, socket, block, args string) (stdout, stderr string, code int) {
	t.Helper()
	return runLocal(t, "", block, "-S "+socket+" "+args)
}

// runLocal is runMain with socket as this machine's server ($REX_SERVER)
// and no -S, unless args has one.
func runLocal(t *testing.T, socket, block, args string) (stdout, stderr string, code int) {
	t.Helper()
	dir := t.TempDir()
	cmd := exec.Command(os.Args[0])
	env := append(testEnv(), "HOME="+dir, "XDG_CONFIG_HOME=", "TREX_TEST_MAIN=1", "TREX_TEST_ARGS=-tmux-conf=false "+args)
	if socket != "" {
		env = append(slices.DeleteFunc(env, func(kv string) bool { return strings.HasPrefix(kv, "REX_SERVER=") }), "REX_SERVER=unix://"+socket)
	}
	if block != "-" {
		env = append(env, "REX_BLOCK="+block)
	}
	cmd.Env = env
	var o, e strings.Builder
	cmd.Stdout, cmd.Stderr = &o, &e
	err := cmd.Run()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatal(err)
	}
	return o.String(), e.String(), cmd.ProcessState.ExitCode()
}

const nestedLine = "trex: sessions should be nested with care, unset $REX_BLOCK to force\n"

// Inside a pane of the server trex connects to (the server knows
// $REX_BLOCK, in whichever session), attach, a, new and no command are
// refused after one target.resolve, before any call that attaches or
// creates: tmux's message on stderr, exit status 1.
func TestNestedKnownBlock(t *testing.T) {
	const block = "block:0000-pane"
	for _, args := range []string{"", "attach", "a work", "new", "new label"} {
		f := newFakeRex(t, "block:other", block)
		stdout, stderr, code := runMain(t, f.socket, block, args)
		if stdout != "" || stderr != nestedLine || code != 1 {
			t.Errorf("%q: stdout %q, stderr %q, exit %d", args, stdout, stderr, code)
		}
		if got := f.calls(); !slices.Equal(got, []string{"target.resolve"}) {
			t.Errorf("%q: calls %v", args, got)
		}
		f.mu.Lock()
		q := f.queries
		f.mu.Unlock()
		if len(q) != 1 || !slices.Equal(q[0], []string{"session", block}) {
			t.Errorf("%q: target.resolve kinds and queries %v", args, q)
		}
	}
}

// A block the server doesn't know (a pane of another server, or a stale
// variable) doesn't stop trex: it goes on to resolve the session, or to
// create one.
func TestNestedUnknownBlock(t *testing.T) {
	f := newFakeRex(t, "block:other")
	_, stderr, code := runMain(t, f.socket, "block:elsewhere", "attach")
	if code != 1 || stderr != "trex: no sessions; create one with: trex new\n" {
		t.Errorf("attach: stderr %q, exit %d", stderr, code)
	}
	if got := f.calls(); !slices.Equal(got, []string{"target.resolve", "session.list"}) {
		t.Errorf("attach: calls %v", got)
	}
	f = newFakeRex(t, "block:other")
	_, stderr, _ = runMain(t, f.socket, "block:elsewhere", "new")
	if strings.Contains(stderr, "nested") {
		t.Errorf("new: stderr %q", stderr)
	}
	if got := f.calls(); !slices.Equal(got, []string{"target.resolve", "session.create"}) {
		t.Errorf("new: calls %v", got)
	}
}

// A lookup that fails refuses (fails closed), saying why, and creates
// nothing.
func TestNestedLookupFails(t *testing.T) {
	f := newFakeRex(t)
	f.mu.Lock()
	f.resolveErr = "internal"
	f.mu.Unlock()
	_, stderr, code := runMain(t, f.socket, "block:x", "new")
	want := "trex: sessions should be nested with care, unset $REX_BLOCK to force (couldn't look up $REX_BLOCK on the server: target.resolve: internal: internal here)\n"
	if code != 1 || stderr != want {
		t.Errorf("stderr %q, exit %d", stderr, code)
	}
	if got := f.calls(); !slices.Equal(got, []string{"target.resolve"}) {
		t.Errorf("calls %v", got)
	}
}

// No lookup without $REX_BLOCK (unset or empty), nor for a command that
// doesn't attach.
func TestNestedNoLookup(t *testing.T) {
	for _, tc := range []struct{ block, args, call string }{
		{"-", "new", "session.create"},
		{"", "new", "session.create"},
		{"", "attach", "session.list"},
		{"block:0000-pane", "ls", "session.list"},
	} {
		f := newFakeRex(t, "block:0000-pane")
		_, stderr, _ := runMain(t, f.socket, tc.block, tc.args)
		if strings.Contains(stderr, "nested") {
			t.Errorf("REX_BLOCK=%q %s: stderr %q", tc.block, tc.args, stderr)
		}
		if got := f.calls(); !slices.Equal(got, []string{tc.call}) {
			t.Errorf("REX_BLOCK=%q %s: calls %v", tc.block, tc.args, got)
		}
	}
}

// A dial failure is the normal dial error, not a refusal.
func TestNestedDialFails(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "none.sock")
	_, stderr, code := runMain(t, sock, "block:x", "attach")
	if code != 1 || strings.Contains(stderr, "nested") || !strings.Contains(stderr, sock) {
		t.Errorf("stderr %q, exit %d", stderr, code)
	}
}

// nested's answers, status by status: refused only when the server holds
// the block, or can't say.
func TestNestedStatus(t *testing.T) {
	for _, tc := range []struct {
		reply   string
		err     error
		refused bool
		reason  string
	}{
		{`{"results":[{"status":"resolved"}]}`, nil, true, ""},
		{`{"results":[{"status":"not_found"}]}`, nil, false, ""},
		{`{"results":[{"status":"something_new"}]}`, nil, false, ""},
		{`{"results":[{"status":"ambiguous"}]}`, nil, true, "ambiguous"},
		{`{"results":[]}`, nil, true, "0 results"},
		{``, &rex.APIError{Code: "method_not_found", Message: "no such method"}, true, "method_not_found: no such method"},
	} {
		err := nested(context.Background(), stubCaller{tc.reply, tc.err}, "block:x")
		if (err != nil) != tc.refused || err != nil && !errors.Is(err, errNested) || !strings.Contains(errString(err), tc.reason) {
			t.Errorf("%s %v: %v", tc.reply, tc.err, err)
		}
	}
}

type stubCaller struct {
	reply string
	err   error
}

func (s stubCaller) Call(_ context.Context, method string, _, out any) error {
	if method != "target.resolve" {
		return errors.New("unexpected " + method)
	}
	if s.err != nil {
		return s.err
	}
	return json.Unmarshal([]byte(s.reply), out)
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
