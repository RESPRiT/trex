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
	s.Close()
	c.Abandon()
	n, err := c.Reconnect(ctx)
	if err != nil {
		t.Fatal(err)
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
