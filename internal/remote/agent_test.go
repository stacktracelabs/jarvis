package remote

import (
	"context"
	"crypto/tls"
	"fmt"
	"jarvis/internal/pki"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"jarvis/internal/registry"
)

func testAgent(t *testing.T, names ...string) *agent {
	t.Helper()
	store := registry.Store{Dir: t.TempDir()}
	setLocalSites(t, store, names...)
	state, err := Load(store)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := identity(store.Dir)
	if err != nil {
		t.Fatal(err)
	}
	a := &agent{store: store, data: t.TempDir(), state: state, cert: cert, dnsReady: true, sessions: map[string]*session{}}
	t.Cleanup(func() {
		if a.server != nil {
			a.server.Close()
		}
		for _, s := range a.sessions {
			s.tr.CloseIdleConnections()
		}
	})
	return a
}

func setLocalSites(t *testing.T, store registry.Store, names ...string) {
	t.Helper()
	lock, err := store.Lock()
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	s := registry.Initial()
	for _, n := range names {
		project := filepath.Join(store.Dir, n)
		s.Sites = append(s.Sites, registry.Site{Name: n, Project: project, Root: project})
	}
	if err := store.Save(registry.Record{Schema: 1, Active: &s}); err != nil {
		t.Fatal(err)
	}
}

func serveEnvironment(t *testing.T, a *agent) (string, string) {
	t.Helper()
	if _, err := pki.EnsureAuthority(filepath.Join(a.data, "remote", "web-pki")); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	a.serveListener(ln)
	code, err := a.enable(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	return ln.Addr().String(), code
}

func TestTrustedNamesResolveToPeerAddress(t *testing.T) {
	s := State{Peers: map[string]Peer{}, Owners: map[string]string{}}
	const first = "192.0.2.1:7443"
	const second = "192.0.2.2:7443"
	s.Peers[first] = Peer{Trusted: true, Sites: Catalog{"shop": "8.5", "other": "8.4"}}
	s.resolve(Catalog{"other": "8.4"})
	s.Peers[second] = Peer{Sites: Catalog{"shop": "8.4", "extra": "8.5"}}
	s.resolve(nil)
	b, err := s.hosts()
	if err != nil || b != "192.0.2.1 other.test\n192.0.2.1 shop.test\n" {
		t.Fatal(b, err)
	}
	s.Peers[second] = Peer{Trusted: true, Sites: s.Peers[second].Sites}
	s.resolve(nil)
	if s.Owners["shop"] != first || s.Owners["extra"] != second {
		t.Fatal(s.Owners)
	}
	delete(s.Peers, first)
	s.resolve(nil)
	if s.Owners["shop"] != second {
		t.Fatal(s.Owners)
	}
}
func TestPairingChecksBothIdentitiesAndConsumesCode(t *testing.T) {
	server := testAgent(t, "demo")
	ep, code := serveEnvironment(t, server)
	first := testAgent(t)
	second := testAgent(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pin, secret, err := parseCode(code)
	if err != nil {
		t.Fatal(err)
	}
	tr := peerTransport(second.cert, pin)
	defer tr.CloseIdleConnections()
	var sites Catalog
	if err = control(ctx, tr, ep, "/environment", "", &sites); err == nil {
		t.Fatal("unpaired client could list sites")
	}
	req, _ := http.NewRequestWithContext(ctx, "GET", "https://"+ep+"/", nil)
	req.Host = "demo.test"
	resp, err := tr.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 403 {
		t.Fatalf("unpaired web request: %s", resp.Status)
	}
	if err = first.connect(ctx, ep, fingerprint(second.cert.Certificate[0])+"."+secret); err == nil {
		t.Fatal("accepted wrong server identity")
	}
	if err = first.connect(ctx, ep, code); err != nil {
		t.Fatal(err)
	}
	if err = first.connect(ctx, ep, code); err == nil {
		t.Fatal("paired device reused a consumed code")
	}
	if err = second.connect(ctx, ep, code); err == nil {
		t.Fatal("replayed pairing code")
	}
	code, err = server.enable(ep)
	if err != nil {
		t.Fatal(err)
	}
	server.mu.Lock()
	server.invite.expires = time.Now().Add(-time.Second)
	server.mu.Unlock()
	if err = second.connect(ctx, ep, code); err == nil {
		t.Fatal("accepted expired pairing code")
	}
	// Refreshing an invitation preserves already authorized clients.
	if err = control(ctx, first.sessions[ep].tr, ep, "/environment", "", &environment{}); err != nil {
		t.Fatal(err)
	}
}

func TestHotPortFollowsActualTLSOrigin(t *testing.T) {
	site := registry.Site{Name: "shop", Root: t.TempDir()}
	path := filepath.Join(site.Root, "hot")
	for u, want := range map[string]uint16{"https://shop.test:5173": 5173, "https://shop.test:5174/": 5174, "http://shop.test:5173": 0, "https://another.test:5173": 0, "https://shop.test:443": 0, "https://me@shop.test:5173": 0} {
		if err := os.WriteFile(path, []byte(u), 0600); err != nil {
			t.Fatal(err)
		}
		if got := hotPort(site); got != want {
			t.Errorf("%s: %d != %d", u, got, want)
		}
	}
}

func TestDirectRequestPreservesOriginAndPort(t *testing.T) {
	app := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "shop.test:5174" || r.Header.Get("Origin") != "https://shop.test" || r.URL.RequestURI() != "/@vite/client?x=a%2Bb" {
			t.Errorf("changed request %v", r)
		}
		w.WriteHeader(204)
	}))
	defer app.Close()
	tr := app.Client().Transport.(*http.Transport).Clone()
	tr.TLSClientConfig.ServerName = "example.com"
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr != "shop.test:5174" {
			return nil, fmt.Errorf("unexpected upstream %s", addr)
		}
		return (&net.Dialer{}).DialContext(ctx, network, app.Listener.Addr().String())
	}
	defer tr.CloseIdleConnections()
	p := publisher{routes: map[uint16]map[string]bool{5174: {"shop.test": true}}, local: tr}
	for name, want := range map[string]int{"shop.test": 204, "other.test": 404} {
		r := httptest.NewRequest("GET", "/@vite/client?x=a%2Bb", nil)
		r.Host = name + ":5174"
		r.TLS = &tls.ConnectionState{ServerName: "shop.test"}
		r.Header.Set("Origin", "https://shop.test")
		w := httptest.NewRecorder()
		p.serve(5174, w, r)
		if w.Code != want {
			t.Fatal(name, w.Code)
		}
	}
}
