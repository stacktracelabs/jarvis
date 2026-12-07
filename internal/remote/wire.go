package remote

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const controlHost = "jarvis.invalid"

func Endpoint(raw string) (string, error) {
	ap, err := netip.ParseAddrPort(raw)
	if err != nil || ap.Port() == 0 || ap.Addr().Unmap().IsUnspecified() || ap.Addr().Unmap().IsMulticast() {
		return "", fmt.Errorf("expected a specific IP and port, got %q", raw)
	}
	return netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port()).String(), nil
}

func peerTransport(cert tls.Certificate, pin string) *http.Transport {
	return &http.Transport{ForceAttemptHTTP2: true, DisableCompression: true,
		DialContext: (&net.Dialer{Timeout: 4 * time.Second, KeepAlive: 30 * time.Second}).DialContext, TLSHandshakeTimeout: 5 * time.Second,
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert},
			// Pairing supplies the exact self-signed server certificate's fingerprint.
			InsecureSkipVerify: true, VerifyConnection: func(cs tls.ConnectionState) error {
				if len(cs.PeerCertificates) != 1 || fingerprint(cs.PeerCertificates[0].Raw) != pin {
					return errors.New("remote server identity does not match the pairing")
				}
				return nil
			}},
	}
}

func localTransport(data string) (*http.Transport, error) {
	b, err := os.ReadFile(filepath.Join(data, "ca.crt"))
	if err != nil {
		return nil, err
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(b) {
		return nil, errors.New("invalid local Jarvis CA")
	}
	dialer := net.Dialer{Timeout: 4 * time.Second}
	return &http.Transport{DisableCompression: true, TLSHandshakeTimeout: 5 * time.Second, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots},
		DialContext: func(ctx context.Context, _, address string) (net.Conn, error) {
			_, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, err
			}
			return dialer.DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", port))
		}}, nil
}

func control(ctx context.Context, tr http.RoundTripper, endpoint, path, secret string, dest any) error {
	method := http.MethodGet
	if path == "/pair" {
		method = http.MethodPost
	}
	u := url.URL{Scheme: "https", Host: endpoint, Path: path}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), strings.NewReader(secret))
	if err != nil {
		return err
	}
	req.Host = controlHost
	resp, err := tr.RoundTrip(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("remote %s returned %s", path, resp.Status)
	}
	if dest == nil {
		_, err = io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))
		return err
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(dest)
}

func forward(w http.ResponseWriter, r *http.Request, tr http.RoundTripper, target string) {
	if r.Method == http.MethodConnect || r.URL.IsAbs() {
		http.Error(w, "Invalid site request", 400)
		return
	}
	proxy := httputil.ReverseProxy{Transport: tr, Rewrite: func(p *httputil.ProxyRequest) {
		p.Out.URL.Scheme = "https"
		p.Out.URL.Host = target
		p.Out.Host = r.Host
		// Preserve application query strings (including duplicate keys and ordering).
		p.Out.URL.RawQuery = p.In.URL.RawQuery

	}, ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
		http.Error(w, "Jarvis environment unavailable", http.StatusServiceUnavailable)
	}}
	proxy.ServeHTTP(w, r)
}
