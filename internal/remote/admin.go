package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"time"
)

type Command struct {
	Action   string
	Endpoint string
	Code     string
}
type Result struct {
	Revision string          `json:",omitempty"`
	Code     string          `json:",omitempty"`
	Online   map[string]bool `json:",omitempty"`
}

func (a *agent) admin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	var c Command
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&c); err != nil {
		http.Error(w, "invalid command", 400)
		return
	}
	var result Result
	var err error
	switch c.Action {
	case "status":
		result.Revision = a.revision
		a.mu.Lock()
		result.Online = map[string]bool{}
		for endpoint, s := range a.sessions {
			result.Online[endpoint] = s.online
		}
		a.mu.Unlock()
	case "reload":
		a.mu.Lock()
		a.dnsReady = false
		err = a.update(func(*State) {})
		if err == nil && !a.dnsReady {
			err = a.publishDNS()
		}
		a.mu.Unlock()
	case "enable":
		result.Code, err = a.enable(c.Endpoint)
	case "trust":
		a.mu.Lock()
		p := a.state.Peers[c.Endpoint]
		if p.Authority == "" || fingerprint([]byte(p.Authority)) != c.Code {
			err = errors.New("peer authority changed during trust installation")
		} else {
			p.Trusted = true
			err = a.update(func(s *State) { s.Peers[c.Endpoint] = p })
			if err == nil && !a.dnsReady {
				err = a.publishDNS()
			}
		}
		a.mu.Unlock()
	case "disable":
		err = a.disable()
	case "disconnect":
		err = a.disconnect(c.Endpoint)
	case "connect":
		err = a.connect(r.Context(), c.Endpoint, c.Code)
	default:
		err = errors.New("unknown remote command")
	}
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	json.NewEncoder(w).Encode(result)
}

func Call(data string, c Command) (Result, error) {
	tr := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", filepath.Join(data, "remote", "admin.sock"))
	}}
	defer tr.CloseIdleConnections()
	b, err := json.Marshal(c)
	if err != nil {
		return Result{}, err
	}
	client := http.Client{Transport: tr, Timeout: 20 * time.Second}
	resp, err := client.Post("http://jarvis/", "application/json", bytes.NewReader(b))
	if err != nil {
		return Result{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return Result{}, errors.New(strings.TrimSpace(string(b)))
	}
	var result Result
	err = json.NewDecoder(resp.Body).Decode(&result)
	return result, err
}
