package host

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"jarvis/internal/registry"
)

const (
	httpSocket   = macRun + "/http.sock"
	httpsSocket  = macRun + "/https.sock"
	healthSocket = macRun + "/health.sock"
	dnsPort      = "15353"
)

func phpSocket(v string) string { return macRun + "/php-" + v + ".sock" }

func canDial(network, address string) bool {
	c, err := net.DialTimeout(network, address, 400*time.Millisecond)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

func configureFPM(u, v string) error {
	if !registry.Supported(v) {
		return fmt.Errorf("unsupported PHP branch %q", v)
	}
	name := "php-" + v
	path := filepath.Join(macRun, name+".conf")
	config := fmt.Sprintf(`[global]
daemonize = no
error_log = %s/%s.log
[jarvis]
listen = %s
listen.mode = 0600
pm = ondemand
pm.max_children = 10
pm.process_idle_timeout = 15s
clear_env = yes
security.limit_extensions = .php
`, macRun, name, phpSocket(v))
	changed, err := writeMacFile(path, []byte(config))
	if err != nil {
		return err
	}
	fpm := filepath.Join(brewPrefix(), "opt", "php@"+v, "sbin/php-fpm")
	if err := runMac(exec.Command(fpm, "--test", "--fpm-config", path)); err != nil {
		return err
	}
	job := macJob{name: name, user: u, args: []string{fpm, "--nodaemonize", "--fpm-config", path}}
	return job.ensure([]byte(config), changed, func() bool { return canDial("unix", phpSocket(v)) })
}

func nginxConfig(c Config) ([]byte, error) {
	sites, err := NginxUnixSites(c, phpSocket, httpSocket, httpsSocket)
	if err != nil {
		return nil, err
	}
	var b strings.Builder
	fmt.Fprintf(&b, `worker_processes 1;
error_log %s/nginx.log;
pid %s/nginx.pid;
events { worker_connections 512; }
http {
    access_log off;
    include %s/etc/nginx/mime.types;
    default_type application/octet-stream;
    client_body_temp_path %s/client;
    proxy_temp_path %s/proxy;
    fastcgi_temp_path %s/fastcgi;
    uwsgi_temp_path %s/uwsgi;
    scgi_temp_path %s/scgi;
`, macRun, macRun, brewPrefix(), macRun, macRun, macRun, macRun, macRun)
	for _, s := range c.Sites {
		cert, err := os.ReadFile(s.CertFile)
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(&b, "    # %s leaf %x\n", s.Name, sha256.Sum256(cert))
	}
	b.WriteString(sites)
	return []byte(b.String()), nil
}

func configureNginx(u string, config []byte) error {
	// The receipt must represent the generation actually serving requests.
	// In particular, a successful SIGHUP returns before nginx switches its
	// workers. This private endpoint also detects a previously missed reload.
	revision := fmt.Sprintf("%x", sha256.Sum256(config))
	config = append(config, fmt.Sprintf("server { listen unix:%s; return 200 %s; }\n}\n", healthSocket, revision)...)
	// A process killed during a crash cannot unlink its Unix listeners.
	// Remove only a refused socket in our private directory. Preserve files,
	// symlinks, active listeners and sockets with other connection errors.
	for _, path := range []string{httpSocket, httpsSocket, healthSocket} {
		fi, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if fi.Mode()&os.ModeSocket == 0 {
			return fmt.Errorf("unexpected file at nginx socket %s", path)
		}
		conn, err := net.DialTimeout("unix", path, 400*time.Millisecond)
		if err == nil {
			conn.Close()
			continue
		}
		if errors.Is(err, syscall.ECONNREFUSED) {
			if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}
	path := filepath.Join(macRun, "nginx.conf")
	nginx := filepath.Join(brewPrefix(), "opt/nginx/bin/nginx")
	tmp, err := os.CreateTemp(macRun, "nginx-candidate-*.conf")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(config)
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	args := []string{"-p", macRun + "/", "-e", macRun + "/nginx.log", "-g", "daemon off;"}
	test := append(append([]string{}, args...), "-t", "-c", tmp.Name())
	if err := runMac(exec.Command(nginx, test...)); err != nil {
		return fmt.Errorf("validate candidate nginx configuration: %w", err)
	}
	old, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	changed := !bytes.Equal(old, config)
	if changed {
		if err := os.Rename(tmp.Name(), path); err != nil {
			return err
		}
		fmt.Fprintln(os.Stderr, "Updated", path)
	}
	args = append(args, "-c", path)
	job := macJob{name: "nginx", user: u, args: append([]string{nginx}, args...)}
	transport := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", healthSocket)
	}}
	defer transport.CloseIdleConnections()
	client := http.Client{Transport: transport, Timeout: time.Second}
	return job.ensure(config, changed, func() bool {
		if !canDial("unix", httpSocket) || !canDial("unix", httpsSocket) {
			return false
		}
		res, err := client.Get("http://localhost/")
		if err != nil {
			return false
		}
		defer res.Body.Close()
		body, err := io.ReadAll(io.LimitReader(res.Body, 128))
		return err == nil && res.StatusCode == http.StatusOK && string(body) == revision
	})
}

func verifyWeb(s Site) error {
	// Bypass HTTP proxy environment settings. Compare the served leaf to the
	// desired certificate and also require normal platform trust and hostname
	// verification. This detects a missed reload after certificate renewal.
	leaf, err := os.ReadFile(s.CertFile)
	if err != nil {
		return err
	}
	block, _ := pem.Decode(leaf)
	if block == nil {
		return fmt.Errorf("invalid certificate at %s", s.CertFile)
	}
	d := &net.Dialer{Timeout: 2 * time.Second}
	conn, err := tls.DialWithDialer(d, "tcp4", "127.0.0.1:443", &tls.Config{ServerName: s.Name, MinVersion: tls.VersionTLS12})
	if err != nil {
		return err
	}
	defer conn.Close()
	if !bytes.Equal(conn.ConnectionState().PeerCertificates[0].Raw, block.Bytes) {
		return fmt.Errorf("%s is serving an older certificate", s.Name)
	}
	return nil
}

func Configure(c Config) error {
	u, err := developer()
	if err != nil {
		return err
	}
	config, err := nginxConfig(c)
	if err != nil {
		return err
	}
	if err := ensureMacRuntime(u); err != nil {
		return err
	}
	if err := secureRootDir(macDaemons); err != nil {
		return err
	}
	resolver := []byte("# Managed by Jarvis\nnameserver 127.0.0.1\nport " + dnsPort + "\n")
	if err := ensureRootDir(macResolver); err != nil {
		return err
	}
	resolverPath := filepath.Join(macResolver, "test")
	if existing, err := os.ReadFile(resolverPath); err == nil && !bytes.HasPrefix(existing, []byte("# Managed by Jarvis\n")) {
		return fmt.Errorf("foreign .test resolver at %s; inspect its configuration before installing Jarvis", resolverPath)
	}
	dns := macJob{name: "dnsmasq", user: "nobody", args: []string{filepath.Join(brewPrefix(), "opt/dnsmasq/sbin/dnsmasq"),
		"--keep-in-foreground", "--conf-file=/dev/null", "--pid-file=", "--log-facility=-",
		"--port=" + dnsPort, "--listen-address=127.0.0.1", "--bind-interfaces", "--no-hosts", "--no-resolv",
		"--local=/test/", "--address=/test/127.0.0.1"}}
	if c.RemoteDir != "" {
		dns.user = u.Username
		dns.args[3] = "--pid-file=" + filepath.Join(c.RemoteDir, "dns.pid")
		dns.args = append(dns.args, "--addn-hosts="+filepath.Join(c.RemoteDir, "hosts"))
	}
	relays := []macJob{
		{name: "http", port: "80", user: u.Username, args: []string{"/usr/bin/nc", "-U", httpSocket}},
		{name: "https", port: "443", user: u.Username, args: []string{"/usr/bin/nc", "-U", httpsSocket}},
	}
	for _, j := range relays {
		if err := j.checkPort("TCP", j.port); err != nil {
			return err
		}
	}
	for _, proto := range []string{"TCP", "UDP"} {
		if err := dns.checkPort(proto, dnsPort); err != nil {
			return err
		}
	}
	if err := macTrust(c.CACert); err != nil {
		return err
	}
	for _, v := range c.Versions {
		if err := configureFPM(u.Username, v); err != nil {
			return err
		}
	}
	if err := configureNginx(u.Username, config); err != nil {
		return err
	}
	for _, j := range relays {
		if err := j.ensure(nil, false, func() bool { return canDial("tcp4", "127.0.0.1:"+j.port) && canDial("tcp6", "[::1]:"+j.port) }); err != nil {
			return err
		}
	}
	if err := dns.ensure(nil, false, func() bool {
		out, err := exec.Command("/usr/bin/dig", "+short", "+tries=1", "+time=1", "-p", dnsPort, "@127.0.0.1", "jarvis-check.test.", "A").Output()
		return err == nil && strings.TrimSpace(string(out)) == "127.0.0.1"
	}); err != nil {
		return err
	}
	if _, err := putRootFile(resolverPath, resolver, []byte("# Managed by Jarvis\n")); err != nil {
		return err
	}
	for deadline := time.Now().Add(12 * time.Second); ; {
		out, err := exec.Command("/usr/bin/dscacheutil", "-q", "host", "-a", "name", "jarvis-check.test").Output()
		if err == nil && strings.Contains(string(out), "ip_address: 127.0.0.1") {
			break
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("system resolver did not resolve jarvis-check.test through %s", resolverPath)
		}
		time.Sleep(250 * time.Millisecond)
	}
	for _, s := range c.Sites {
		for deadline := time.Now().Add(8 * time.Second); ; {
			err := verifyWeb(s)
			if err == nil {
				break
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("verify HTTPS for %s: %w", s.Name, err)
			}
			time.Sleep(200 * time.Millisecond)
		}
	}
	return nil
}

// launchd owns privileged TCP sockets. The developer's agent terminates TLS.
func DirectPorts(data, address string) error {
	u, err := developer()
	if err != nil {
		return err
	}
	for _, port := range []string{"80", "443"} {
		job := macJob{name: "lan-" + port, user: u.Username, port: port, address: address, args: []string{"/usr/bin/nc", "-U", filepath.Join(data, "remote", "lan-"+port+".sock")}}
		if address != "" {
			probe := func() bool {
				c, e := net.DialTimeout("tcp", net.JoinHostPort(address, port), time.Second)
				if e != nil {
					return false
				}
				c.Close()
				return true
			}
			if err = job.ensure(nil, false, probe); err != nil {
				return err
			}
			continue
		}
		b, e := os.ReadFile(job.path())
		if os.IsNotExist(e) {
			continue
		}
		if e != nil {
			return e
		}
		if !bytes.HasPrefix(b, []byte(plistMarker)) {
			return fmt.Errorf("unmanaged launch daemon at %s", job.path())
		}
		status, e := job.status()
		if e != nil {
			return e
		}
		if status != "" {
			if e = launchMac("bootout", job.target()); e != nil {
				return e
			}
		}
		if e = adminMac(nil, "/bin/rm", "--", job.path()); e != nil {
			return e
		}
	}
	return nil
}
