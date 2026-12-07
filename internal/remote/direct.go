package remote

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"jarvis/internal/pki"
	"jarvis/internal/registry"
)

type siteCert struct {
	pair      *tls.Certificate
	refreshed time.Time
}
type portServer struct {
	server *http.Server
	cancel context.CancelFunc
}

func (s portServer) close() { s.cancel(); s.server.Close() }

type publisher struct {
	store     registry.Store
	data      string
	endpoint  netip.AddrPort
	local     *http.Transport
	servers   map[uint16]portServer
	reconcile sync.Mutex
	closed    bool
	sites     map[string]registry.Site
	mu        sync.RWMutex
	routes    map[uint16]map[string]bool
	certs     map[string]siteCert
}

func (a *agent) open(endpoint string) error {
	ap, err := netip.ParseAddrPort(endpoint)
	if err != nil {
		return err
	}
	if !ap.Addr().IsGlobalUnicast() || ap.Port() == 80 || ap.Port() == 443 {
		return errors.New("choose a LAN interface address and a control port distinct from 80 and 443")
	}
	ln, err := net.Listen("tcp", endpoint)
	if err != nil {
		return err
	}
	p := &publisher{store: a.store, data: a.data, endpoint: ap, local: a.local, servers: map[uint16]portServer{}}
	if _, err = pki.EnsureAuthority(p.authorityDir()); err == nil {
		err = p.sync()
	}
	if err != nil {
		ln.Close()
		p.close()
		return err
	}
	a.direct = p
	a.serveListener(ln)
	return nil
}
func (p *publisher) authorityDir() string { return filepath.Join(p.data, "remote", "web-pki") }
func (p *publisher) close() {
	p.reconcile.Lock()
	defer p.reconcile.Unlock()
	p.closed = true
	for _, s := range p.servers {
		s.close()
	}
}
func hotPort(site registry.Site) uint16 {
	path := filepath.Join(site.Root, "hot")
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > 4096 {
		return 0
	}
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil || len(b) > 4096 {
		return 0
	}
	u, err := url.Parse(strings.TrimSpace(string(b)))
	if err != nil || u.Scheme != "https" || u.Hostname() != site.Name+".test" || u.User != nil {
		return 0
	}
	n, err := strconv.ParseUint(u.Port(), 10, 16)
	if err != nil || n < 1024 {
		return 0
	}
	return uint16(n)
}
func (p *publisher) sync() error {
	p.reconcile.Lock()
	defer p.reconcile.Unlock()
	if p.closed {
		return net.ErrClosed
	}
	r, err := p.store.Load()
	if err != nil {
		return err
	}
	routes := map[uint16]map[string]bool{80: {}, 443: {}}
	certs := map[string]siteCert{}
	sites := map[string]registry.Site{}
	if r.Active != nil {
		for _, site := range r.Active.Sites {
			name := site.Name + ".test"
			sites[name] = site
			cert := p.certs[name]
			if cert.pair == nil || time.Since(cert.refreshed) > 24*time.Hour {
				crt, key, err := pki.EnsureSite(p.authorityDir(), name)
				if err != nil {
					return err
				}
				pair, err := tls.LoadX509KeyPair(crt, key)
				if err != nil {
					return err
				}
				cert = siteCert{&pair, time.Now()}
			}
			certs[name] = cert
			routes[80][name] = true
			routes[443][name] = true
			ports := append(reverbPorts(p.data, site), hotPort(site))
			for _, port := range ports {
				if port < 1024 || port == p.endpoint.Port() {
					continue
				}
				if routes[port] == nil {
					routes[port] = map[string]bool{}
				}
				routes[port][name] = true
			}
		}
	}
	p.mu.Lock()
	p.routes = routes
	p.certs = certs
	p.sites = sites
	p.mu.Unlock()
	for port, s := range p.servers {
		if routes[port] == nil {
			s.close()
			delete(p.servers, port)
		}
	}
	var failures []error
	for port := range routes {
		if _, ok := p.servers[port]; ok {
			continue
		}
		err := p.start(port)
		if err != nil {
			failures = append(failures, fmt.Errorf("publish port %d: %w", port, err))
		}
	}
	return errors.Join(failures...)
}
func (p *publisher) start(port uint16) error {
	n := strconv.Itoa(int(port))
	var ln net.Listener
	var err error
	if runtime.GOOS == "darwin" && port < 1024 {
		ln, err = unixListener(filepath.Join(p.data, "remote", "lan-"+n+".sock"))
	} else {
		ln, err = net.Listen("tcp", net.JoinHostPort(p.endpoint.Addr().String(), n))
	}
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	srv := &http.Server{BaseContext: func(net.Listener) context.Context { return ctx }, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { p.serve(port, w, r) })}
	if port != 80 {
		srv.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: func(hi *tls.ClientHelloInfo) (*tls.Certificate, error) {
			p.mu.RLock()
			defer p.mu.RUnlock()
			if !p.routes[port][hi.ServerName] {
				return nil, errors.New("unknown site on this port")
			}
			return p.certs[hi.ServerName].pair, nil
		}}
		ln = tls.NewListener(ln, srv.TLSConfig)
	}
	p.servers[port] = portServer{srv, cancel}
	go func() {
		if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
			log.Print(err)
		}
	}()
	return nil
}
func (p *publisher) serve(port uint16, w http.ResponseWriter, r *http.Request) {
	name := r.Host
	if h, n, err := net.SplitHostPort(r.Host); err == nil {
		if n != strconv.Itoa(int(port)) {
			http.NotFound(w, r)
			return
		}
		name = h
	}
	p.mu.RLock()
	allow := p.routes[port][name]
	site := p.sites[name]
	p.mu.RUnlock()
	if !allow || (port != 80 && (r.TLS == nil || r.TLS.ServerName != name)) {
		http.NotFound(w, r)
		return
	}
	if port == 80 {
		http.Redirect(w, r, "https://"+name+r.URL.RequestURI(), http.StatusMovedPermanently)
		return
	}
	// A developer can load the page immediately after Vite starts, before the next
	// catalog poll. Make its asset port reachable before Laravel sends the HTML.
	if port == 443 && (r.Header.Get("Sec-Fetch-Dest") == "document" || strings.Contains(r.Header.Get("Accept"), "text/html")) {
		if vite := hotPort(site); vite != 0 {
			p.mu.RLock()
			ready := p.routes[vite][name]
			p.mu.RUnlock()
			if !ready {
				if err := p.sync(); err != nil {
					log.Print(err)
				}
			}
		}
	}
	forward(w, r, p.local, net.JoinHostPort(name, strconv.Itoa(int(port))))
}
