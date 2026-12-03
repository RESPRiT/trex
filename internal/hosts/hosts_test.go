package hosts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/RESPRiT/trex/internal/rex"
	"github.com/RESPRiT/trex/internal/tunnel"
)

func TestParseEndpoint(t *testing.T) {
	for in, want := range map[string]Endpoint{
		"/a b/s.sock":           {Socket: "/a b/s.sock"},
		"./s.sock":              {Socket: "./s.sock"},
		"unix:///a%20b/s.sock":  {Socket: "/a b/s.sock"},
		"https://h":             {URLs: []string{"https://h"}, host: "h"},
		"http://h:80/p/":        {URLs: []string{"http://h:80/p"}, host: "h"},
		"h.example":             {URLs: []string{"https://h.example", "https://h.example:7297", "http://h.example:7297"}, host: "h.example"},
		"h:99":                  {URLs: []string{"https://h:99", "http://h:99"}, host: "h"},
		"[::1]:99":              {URLs: []string{"https://[::1]:99", "http://[::1]:99"}, host: "::1"},
		"fd7a::1":               {URLs: []string{"https://[fd7a::1]", "https://[fd7a::1]:7297", "http://[fd7a::1]:7297"}, host: "fd7a::1"},
		"[fe80::1%25en0]:80":    {URLs: []string{"https://[fe80::1%25en0]:80", "http://[fe80::1%25en0]:80"}, host: "fe80::1%en0"},
		"[::1]":                 {URLs: []string{"https://[::1]", "https://[::1]:7297", "http://[::1]:7297"}, host: "::1"},
		"https://[fe80::1]:1/x": {URLs: []string{"https://[fe80::1]:1/x"}, host: "fe80::1"},
	} {
		want.Text = in
		if got, err := ParseEndpoint(in); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%q: %+v, %v", in, got, err)
		}
	}
	if e, err := ParseEndpoint("ssh://u@h:22"); err != nil || e.SSH == nil || e.host != "h" || e.URLs != nil {
		t.Errorf("ssh: %+v, %v", e, err)
	}
	for _, in := range []string{"", "ftp://h", "tailnet://h", "unix://h/s", "unix://", "https://", "https://u:secret@h", "u@h",
		"h?q", "https://h#f", "h:0", "h:99999", "h:x", "h:", "ssh://$(id)", "ssh://a;b", "ssh://x%3Bid@h", "my host", "ssh://", "https://u:secret@h:bad"} {
		if e, err := ParseEndpoint(in); err == nil {
			t.Errorf("%q: %+v, want an error", in, e)
		} else if strings.Contains(err.Error(), "secret") {
			t.Errorf("%q: the error shows the password: %v", in, err)
		}
	}
}

func TestResolve(t *testing.T) {
	list := func(context.Context) ([]Host, error) {
		return []Host{
			{Label: "Studio", Endpoints: []string{"ftp://no", "/s.sock", "ssh://h"}},
			{Label: "my host", Endpoints: []string{"h:1"}},
			{Label: "useless", Endpoints: []string{"ftp://no"}},
			{Label: "h:1", Endpoints: []string{"/no"}},
		}, nil
	}
	unlisted := func(context.Context) ([]Host, error) { return nil, errors.New("no server") }
	never := func(context.Context) ([]Host, error) {
		t.Error("listed the hosts for an address")
		return nil, nil
	}
	ctx := context.Background()
	for _, tc := range []struct {
		in        string
		list      func(context.Context) ([]Host, error)
		name      string
		endpoints []string // nil for an error
	}{
		{"studio", list, "Studio", []string{"/s.sock", "ssh://h"}},
		{"my host", list, "my host", []string{"h:1"}},
		{"useless", list, "", nil},
		{"other", list, "other", []string{"other"}},
		{"not a host", list, "", nil},
		{"other", unlisted, "other", []string{"other"}},
		{"my host", unlisted, "", nil},
		{"h:1", never, "h", []string{"h:1"}},
		{"/s", never, "", []string{"/s"}},
		{"ssh://u@h", never, "h", []string{"ssh://u@h"}},
		{"", never, "", nil},
	} {
		srv, err := Resolve(ctx, tc.in, tc.list)
		var got []string
		for _, e := range srv.Endpoints {
			got = append(got, e.Text)
		}
		if srv.Name != tc.name || !reflect.DeepEqual(got, tc.endpoints) || (err != nil) != (tc.endpoints == nil) {
			t.Errorf("%q: %q %q, %v", tc.in, srv.Name, got, err)
		}
	}
	for _, in := range []string{"me:secret@h", "me:secret@h:80"} {
		if _, err := Resolve(ctx, in, list); err == nil || strings.Contains(err.Error(), "secret") {
			t.Errorf("%q: %v", in, err)
		}
	}
	// A socket in the working directory, as -S always took.
	t.Chdir(shortDir(t))
	ln, err := net.Listen("unix", "here.sock")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if srv, err := Resolve(ctx, "here.sock", list); err != nil || srv.Name != "" || srv.Endpoints[0].Socket != "here.sock" {
		t.Errorf("here.sock: %+v, %v", srv, err)
	}
}

// shortDir is a directory whose path leaves room for a socket's name.
func shortDir(t *testing.T) string {
	dir, err := os.MkdirTemp("/tmp", "trex-hosts-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

// server is a Rex server with a host list: a hosts.list for its label
// changes it, and tells the connection so.
func server(label string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"rex.control.v1"}})
		if err != nil {
			return
		}
		defer ws.CloseNow()
		ctx := r.Context()
		ws.Read(ctx)
		ws.Write(ctx, websocket.MessageText, []byte(`{"type":"welcome","protocol":"rex.control.v1"}`))
		for {
			_, b, err := ws.Read(ctx)
			if err != nil {
				return
			}
			var m struct{ ID string }
			json.Unmarshal(b, &m)
			ws.Write(ctx, websocket.MessageText, fmt.Appendf(nil,
				`{"type":"response","id":%q,"payload":{"hosts":[{"id":"host:1","label":%q,"endpoints":["h"],"new":1}],"hash":"x"}}`, m.ID, label))
			ws.Write(ctx, websocket.MessageText, []byte(`{"type":"event","seq":1,"payload":{"type":"other","payload":{}}}`))
			ws.Write(ctx, websocket.MessageText, []byte(`{"type":"event","seq":2,"payload":{"type":"hosts_changed","payload":{"hash":"y"}}}`))
		}
	})
}

// listen serves label's server on a socket.
func listen(t *testing.T, label string) string {
	socket := filepath.Join(shortDir(t), "s")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: server(label)}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return socket
}

func TestSource(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	src, err := Open(ctx, listen(t, "a"), "test")
	if err != nil {
		t.Fatal(err)
	}
	got, err := src.List(ctx)
	if want := []Host{{ID: "host:1", Label: "a", Endpoints: []string{"h"}}}; err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%+v, %v", got, err)
	}
	wait := func(want bool) {
		t.Helper()
		select {
		case _, ok := <-src.Changed():
			if ok != want {
				t.Errorf("Changed: %v, want %v", ok, want)
			}
		case <-ctx.Done():
			t.Fatal("no change")
		}
	}
	wait(true)
	src.Close()
	wait(false)
}

func labelOf(t *testing.T, conn *rex.Conn) string {
	t.Helper()
	s := &serverSource{conn: conn}
	l, err := s.List(context.Background())
	if err != nil || len(l) != 1 {
		t.Fatalf("%+v, %v", l, err)
	}
	return l[0].Label
}

func TestConnect(t *testing.T) {
	ctx := context.Background()
	web := httptest.NewServer(server("web"))
	defer web.Close()
	socket := listen(t, "socket")
	var opened, closed []string
	open := func(_ context.Context, target tunnel.Target) (string, func(), error) {
		opened = append(opened, target.Host)
		switch target.Host {
		case "refused":
			return "", nil, errors.New("ssh to refused: no")
		case "empty":
			return "/nonexistent/s", func() { closed = append(closed, target.Host) }, nil
		}
		return socket, func() { closed = append(closed, target.Host) }, nil
	}
	hostport := strings.TrimPrefix(web.URL, "http://")
	for _, tc := range []struct {
		endpoints      []string
		want           string // the server reached, or what the error says
		opened, closed []string
		fails          bool
	}{
		{[]string{socket}, "socket", nil, nil, false},
		{[]string{"unix://" + socket}, "socket", nil, nil, false},
		{[]string{web.URL}, "web", nil, nil, false},
		{[]string{hostport}, "web", nil, nil, false}, // https refused, then http
		{[]string{"/nonexistent/s", web.URL}, "web", nil, nil, false},
		{[]string{"ssh://refused", "ssh://empty", "ssh://ok", web.URL}, "socket", []string{"refused", "empty", "ok"}, []string{"empty", "ok"}, false},
		{[]string{"ssh://empty", "/nonexistent/t"}, "ssh://empty", []string{"empty"}, []string{"empty"}, true},
	} {
		opened, closed = nil, nil
		srv, err := Host{Label: "h", Endpoints: tc.endpoints}.Server()
		if err != nil {
			t.Fatal(err)
		}
		conn, closeIt, err := srv.Connect(ctx, "test", open)
		if (err != nil) != tc.fails {
			t.Errorf("%q: %v", tc.endpoints, err)
		}
		if err != nil {
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("%q: %v", tc.endpoints, err)
			}
		} else {
			go func() {
				for range conn.Events {
				}
			}()
			if got := labelOf(t, conn); got != tc.want {
				t.Errorf("%q: reached %s", tc.endpoints, got)
			}
			conn.Close()
			closeIt()
		}
		if !reflect.DeepEqual(opened, tc.opened) || !reflect.DeepEqual(closed, tc.closed) {
			t.Errorf("%q: opened %q, closed %q", tc.endpoints, opened, closed)
		}
	}
	// A name that may have been a label says so if the list wasn't there.
	srv := Server{Endpoints: []Endpoint{{Socket: "/nonexistent/s"}}, listErr: errors.New("gone")}
	if _, _, err := srv.Connect(ctx, "test", open); err == nil || !strings.Contains(err.Error(), "can't read the host list (gone)") {
		t.Errorf("%v", err)
	}
	srv = Server{Name: "x", Endpoints: []Endpoint{{Socket: "/nonexistent/s"}, {Socket: "/nonexistent/t"}}, unlisted: true}
	if _, _, err := srv.Connect(ctx, "test", open); err == nil || err.Error() != `no host is called "x", and no server answers: `+
		"/nonexistent/s: dial unix /nonexistent/s: connect: no such file or directory; "+
		"/nonexistent/t: dial unix /nonexistent/t: connect: no such file or directory" {
		t.Errorf("%v", err)
	}
	// Canceled, it tries nothing more.
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	opened = nil
	srv = Server{Endpoints: []Endpoint{{Socket: "/nonexistent/s"}, {SSH: &tunnel.Target{Host: "ok"}}}}
	if _, _, err := srv.Connect(cctx, "test", open); !errors.Is(err, context.Canceled) || opened != nil {
		t.Errorf("canceled: %v, opened %q", err, opened)
	}
}

func TestSplitTarget(t *testing.T) {
	for _, tc := range []struct {
		in, session, host string
		ok                bool
	}{
		{"work", "", "", false},
		{"work@devbox", "work", "devbox", true},
		{"@devbox", "", "devbox", true},
		{"a@b@devbox", "a@b", "devbox", true},
		{"work@ssh://me@devbox", "work", "ssh://me@devbox", true},
		{"a@b@https://devbox:7297", "a@b", "https://devbox:7297", true},
		{"work@", "", "", false},
		{"ssh://me@devbox", "", "", false},
	} {
		s, h, ok := SplitTarget(tc.in)
		if s != tc.session || h != tc.host || ok != tc.ok {
			t.Errorf("%q: %q %q %v", tc.in, s, h, ok)
		}
	}
}

// Under a deadline, an address that never answers leaves the next one time
// to: each attempt gets its share of what's left.
func TestConnectShares(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			defer c.Close() // held open, never answered
		}
	}()
	hang := "http://" + ln.Addr().String()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	srv, err := Host{Label: "h", Endpoints: []string{hang, listen(t, "socket")}}.Server()
	if err != nil {
		t.Fatal(err)
	}
	conn, closeIt, err := srv.Connect(ctx, "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for range conn.Events {
		}
	}()
	if got := labelOf(t, conn); got != "socket" {
		t.Errorf("reached %s", got)
	}
	conn.Close()
	closeIt()
	// ssh gets two addresses' time: two thirds, before one URL.
	ctx, cancel = context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var got time.Duration
	open := func(ctx context.Context, _ tunnel.Target) (string, func(), error) {
		d, _ := ctx.Deadline()
		got = time.Until(d)
		return "", nil, errors.New("no")
	}
	srv, _ = Host{Label: "h", Endpoints: []string{"ssh://x", hang}}.Server()
	srv.Connect(ctx, "test", open)
	if got < 1800*time.Millisecond || got > 2*time.Second {
		t.Errorf("ssh had %v of 3s", got)
	}
	// Out of time, it says which addresses didn't answer.
	ctx, cancel = context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	srv, _ = Host{Label: "h", Endpoints: []string{hang, hang}}.Server()
	if _, _, err := srv.Connect(ctx, "test", nil); err == nil || err.Error() != hang+": no answer; "+hang+": no answer" {
		t.Errorf("%v", err)
	}
}
