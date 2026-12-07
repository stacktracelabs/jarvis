package remote

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"

	"sync"
	"syscall"
	"time"

	"jarvis/internal/registry"
)

type session struct {
	tr              *http.Transport
	online, polling bool
}

func (s *session) close() { s.tr.CloseIdleConnections() }

type agent struct {
	store     registry.Store
	revision  string
	lastLocal Catalog
	data      string
	cert      tls.Certificate
	local     *http.Transport

	mu             sync.Mutex
	state          State
	sessions       map[string]*session
	server         *http.Server
	cancelListener context.CancelFunc
	invite         invitation
	direct         *publisher
	dnsApplied     string
	dnsReady       bool
}

// Call under mu. The registry lock also serializes first ownership with jarvis link.
func (a *agent) update(edit func(*State)) error {
	lock, err := a.store.Lock()
	if err != nil {
		return err
	}
	defer lock.Close()
	s, err := Load(a.store)
	if err != nil {
		return err
	}
	local, err := registeredSites(a.store, true)
	if err != nil {
		return err
	}
	edit(&s)
	s.resolve(local)
	if !reflect.DeepEqual(s, a.state) {
		if err = s.save(a.store); err != nil {
			return err
		}
		a.state = s
	}
	a.lastLocal = local
	if err := a.publishDNS(); err != nil {
		a.dnsReady = false
		log.Printf("publish site DNS: %v", err)
	}
	return nil
}

func (a *agent) inbound(w http.ResponseWriter, r *http.Request) {
	if r.TLS == nil || len(r.TLS.PeerCertificates) != 1 {
		http.Error(w, "Pair this client first", 403)
		return
	}
	client := fingerprint(r.TLS.PeerCertificates[0].Raw)
	if r.Host == controlHost && r.URL.Path == "/pair" && r.Method == http.MethodPost {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 128))
		a.mu.Lock()
		defer a.mu.Unlock()
		if err != nil || a.state.Listen == "" || !a.invite.accepts(string(body)) {
			http.Error(w, "Invalid or expired pairing code", 403)
			return
		}
		if err := a.update(func(s *State) { s.Clients[client] = true }); err != nil {
			http.Error(w, "Could not save pairing", 500)
			return
		}
		a.invite = invitation{}
		w.WriteHeader(200)
		return
	}
	a.mu.Lock()
	allowed := a.state.Listen != "" && a.state.Clients[client]
	a.mu.Unlock()
	if !allowed {
		http.Error(w, "Pair this client first", 403)
		return
	}
	sites, err := registeredSites(a.store, false)
	if err != nil {
		http.Error(w, "Local registry unavailable", 503)
		return
	}
	if r.Host == controlHost && r.Method == http.MethodGet && r.URL.Path == "/environment" {
		pem, err := os.ReadFile(filepath.Join(a.data, "remote", "web-pki", "ca.crt"))
		if err != nil {
			http.Error(w, "Site authority unavailable", 503)
			return
		}
		json.NewEncoder(w).Encode(environment{sites, string(pem)})
		return
	}
	http.NotFound(w, r)
}

type environment struct {
	Sites     Catalog
	Authority string
}

func (a *agent) listen(endpoint string) error {
	ln, err := net.Listen("tcp", endpoint)
	if err != nil {
		return err
	}
	a.serveListener(ln)
	return nil
}

func (a *agent) serveListener(ln net.Listener) {
	ctx, cancel := context.WithCancel(context.Background())
	a.cancelListener = cancel
	srv := &http.Server{BaseContext: func(net.Listener) context.Context { return ctx }, Handler: http.HandlerFunc(a.inbound), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute,
		TLSConfig: &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{a.cert}, ClientAuth: tls.RequireAnyClientCert}}
	a.server = srv
	go func() {
		err := srv.ServeTLS(ln, "", "")
		if !errors.Is(err, http.ErrServerClosed) {
			log.Printf("remote listener: %v", err)
		}
	}()
}

// Hijacked WebSocket connections outlive http.Server.Close. Cancel their
// request contexts as well so the reverse proxy closes the upstream sockets.
func (a *agent) closeListener() error {
	if a.direct != nil {
		a.direct.close()
		a.direct = nil
	}
	a.cancelListener()
	return a.server.Close()
}

func (a *agent) enable(endpoint string) (string, error) {
	endpoint, err := Endpoint(endpoint)
	if err != nil {
		return "", err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.state.Listen != "" && a.state.Listen != endpoint {
		return "", fmt.Errorf("already listening on %s; disable it before choosing another address", a.state.Listen)
	}
	next, code, err := invite(fingerprint(a.cert.Certificate[0]))
	if err != nil {
		return "", err
	}
	if a.server == nil {
		if err = a.open(endpoint); err != nil {
			return "", err
		}
	}
	if err = a.update(func(s *State) { s.Listen = endpoint }); err != nil {
		a.closeListener()
		a.server = nil
		return "", err
	}
	a.invite = next
	return code, nil
}

func (a *agent) disable() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.update(func(s *State) { s.Listen = "" }); err != nil {
		return err
	}
	a.invite = invitation{}
	if a.server != nil {
		err := a.closeListener()
		a.server = nil
		return err
	}
	return nil
}

func (a *agent) connect(ctx context.Context, endpoint, code string) error {
	endpoint, err := Endpoint(endpoint)
	if err != nil {
		return err
	}
	pin, secret, err := parseCode(code)
	if err != nil {
		return err
	}
	if pin == fingerprint(a.cert.Certificate[0]) {
		return errors.New("this is the current environment")
	}
	a.mu.Lock()
	existing := a.state.Peers[endpoint]
	a.mu.Unlock()
	if existing.Pin != "" && existing.Pin != pin {
		return fmt.Errorf("the identity of %s has changed; if you replaced the server, run jarvis disconnect %s before pairing again", endpoint, endpoint)
	}
	tr := peerTransport(a.cert, pin)
	keep := false
	defer func() {
		if !keep {
			tr.CloseIdleConnections()
		}
	}()
	var env environment
	if err = control(ctx, tr, endpoint, "/pair", secret, nil); err != nil {
		return err
	}
	if err = control(ctx, tr, endpoint, "/environment", "", &env); err != nil {
		return err
	}
	if err = env.Sites.validate(); err != nil {
		return err
	}
	if _, err = PeerCA(env.Authority); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if p := a.state.Peers[endpoint]; p.Pin != "" && p.Pin != pin {
		return errors.New("another environment owns this address")
	}
	if existing.Authority != "" && existing.Authority != env.Authority {
		return fmt.Errorf("the site authority changed; disconnect %s before pairing again", endpoint)
	}
	if err = a.update(func(s *State) {
		s.Peers[endpoint] = Peer{Pin: pin, Sites: env.Sites, Authority: env.Authority, Trusted: existing.Trusted && existing.Authority == env.Authority}
	}); err != nil {
		return err
	}
	if old := a.sessions[endpoint]; old != nil {
		old.close()
	}
	a.sessions[endpoint] = &session{tr: tr, online: true}
	keep = true
	return nil
}

func (a *agent) disconnect(endpoint string) error {
	endpoint, err := Endpoint(endpoint)
	if err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err = a.update(func(s *State) { delete(s.Peers, endpoint) }); err != nil {
		return err
	}
	if session := a.sessions[endpoint]; session != nil {
		session.close()
		delete(a.sessions, endpoint)
	}
	return nil
}

func (a *agent) refresh(ctx context.Context, endpoint string, s *session) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var env environment
	err := control(ctx, s.tr, endpoint, "/environment", "", &env)
	sites := env.Sites
	if err == nil {
		err = sites.validate()
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	s.polling = false
	if a.sessions[endpoint] != s {
		return
	}
	if err == nil && env.Authority != a.state.Peers[endpoint].Authority {
		err = errors.New("server site authority changed; pair again")
	}
	s.online = err == nil
	if err != nil {
		s.tr.CloseIdleConnections()
		return
	}
	p := a.state.Peers[endpoint]
	if !maps.Equal(sites, p.Sites) {
		p.Sites = sites
		if err = a.update(func(state *State) { state.Peers[endpoint] = p }); err != nil {
			log.Print(err)
		}
	}
}

func (a *agent) tick(ctx context.Context) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.state.Listen != "" && a.server == nil {
		if err := a.open(a.state.Listen); err != nil {
			log.Print(err)
		}
	}
	if a.direct != nil {
		if err := a.direct.sync(); err != nil {
			log.Print(err)
		}
	}
	for endpoint, s := range a.sessions {
		if !s.polling {
			s.polling = true
			go a.refresh(ctx, endpoint, s)
		}
	}
	// A local unlink can free a formerly conflicting name even with no new catalog.
	if len(a.sessions) == 0 && a.dnsReady {
		return
	}
	local, err := registeredSites(a.store, true)
	if err != nil {
		log.Print(err)
		return
	}
	if !maps.Equal(local, a.lastLocal) || !a.dnsReady {
		if err := a.update(func(*State) {}); err != nil {
			log.Print(err)
		}
	}
}

func unixListener(file string) (net.Listener, error) {
	if err := os.Remove(file); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	ln, err := net.Listen("unix", file)
	if err != nil {
		return nil, err
	}
	if err = os.Chmod(file, 0600); err != nil {
		ln.Close()
		return nil, err
	}
	return ln, nil
}

func Run(ctx context.Context, store registry.Store, data, revision string) error {
	dir := filepath.Join(data, "remote")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	instance, err := os.OpenFile(filepath.Join(dir, "agent.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer instance.Close()
	if err = syscall.Flock(int(instance.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return errors.New("another Jarvis remote agent is running")
	}
	// Only the active service creates and owns its identity.
	cert, err := identity(store.Dir)
	if err != nil {
		return err
	}
	local, err := localTransport(data)
	if err != nil {
		return err
	}
	defer local.CloseIdleConnections()
	state, err := Load(store)
	if err != nil {
		return err
	}
	a := agent{store: store, data: data, revision: revision, cert: cert, local: local, state: state, sessions: map[string]*session{}}
	for endpoint, p := range state.Peers {
		a.sessions[endpoint] = &session{tr: peerTransport(cert, p.Pin)}
	}
	admin, err := unixListener(filepath.Join(dir, "admin.sock"))
	if err != nil {
		return err
	}
	defer admin.Close()
	errs := make(chan error, 1)
	srv := &http.Server{Handler: http.HandlerFunc(a.admin), ReadHeaderTimeout: 10 * time.Second}
	defer srv.Close()
	go func() { errs <- srv.Serve(admin) }()
	a.tick(ctx)
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	defer func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.server != nil {
			a.closeListener()
		}
		for _, s := range a.sessions {
			s.close()
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-errs:
			return err
		case <-t.C:
			a.tick(ctx)
		}
	}
}
