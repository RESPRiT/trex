package rex

import (
	"context"
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// A server at a URL, under a path: control, data and a reconnect.
func TestURL(t *testing.T) {
	f := newFakeServer(t, false)
	mux := http.NewServeMux()
	mux.HandleFunc("/rex/api/control", f.control)
	mux.HandleFunc("/rex/api/data", f.data)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := Dial(ctx, srv.URL+"/rex/", "test")
	if err != nil {
		t.Fatal(err)
	}
	s, err := c.OpenTerminal(ctx, "session:1", "block:1")
	if err != nil {
		t.Fatal(err)
	}
	// The stream's connection, which may have died with the control
	// connection, is replaced when that is. The connection a later
	// reconnect replaces it on counts too.
	read := func() <-chan error {
		ch := make(chan error, 1)
		go func() {
			for {
				if _, err := s.Read(ctx); err != nil {
					ch <- err
					return
				}
			}
		}()
		return ch
	}()
	wsOf := func() *websocket.Conn {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.ws
	}
	n := c
	for range 2 {
		was := wsOf()
		n.Abandon()
		if n, err = n.Reconnect(ctx); err != nil {
			t.Fatal(err)
		}
		for ws := wsOf(); ws == nil || ws == was; ws = wsOf() {
			select {
			case err := <-read:
				t.Fatal(err)
			case <-ctx.Done():
				t.Fatal("the stream wasn't resumed")
			case <-time.After(5 * time.Millisecond):
			}
		}
	}
	s.Close()
	if err := <-read; err != ErrStreamClosed {
		t.Errorf("read: %v", err)
	}
	if len(n.streams.m) != 0 {
		t.Error("a closed stream is still kept")
	}
	if n.Addr != c.Addr {
		t.Errorf("reconnected to %q, not %q", n.Addr, c.Addr)
	}
	n.Close()
}

// Over TLS, a server that would rather speak HTTP/2 gets HTTP/1.1, which
// a WebSocket needs.
func TestURLTLS(t *testing.T) {
	f := newFakeServer(t, false)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(f.control))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	hc := httpClient(nil)
	tr := hc.Transport.(*http.Transport)
	tr.TLSClientConfig = &tls.Config{RootCAs: srv.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs}
	ws, _, err := websocket.Dial(ctx, apiURL(srv.URL, "/api/control"), &websocket.DialOptions{HTTPClient: hc})
	if err != nil {
		t.Fatal(err)
	}
	ws.CloseNow()
	// And a certificate nobody vouches for is refused.
	if _, err := Dial(ctx, srv.URL, "test"); err == nil || !strings.Contains(err.Error(), "certificate") {
		t.Errorf("untrusted certificate: %v", err)
	}
}

// A redirect isn't followed: the hello is for the server asked for.
func TestURLRedirect(t *testing.T) {
	f := newFakeServer(t, false)
	other := httptest.NewServer(http.HandlerFunc(f.control))
	defer other.Close()
	srv := httptest.NewServer(http.RedirectHandler(other.URL, http.StatusTemporaryRedirect))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if c, err := Dial(ctx, srv.URL, "test"); err == nil {
		c.Close()
		t.Error("followed a redirect")
	}
	if n := f.controlDials.Load(); n != 0 {
		t.Errorf("%d dials reached the other server", n)
	}
}
