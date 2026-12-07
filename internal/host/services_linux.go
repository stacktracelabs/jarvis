package host

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"jarvis/internal/registry"
)

const configDir = "/etc/jarvis"

func systemctl(args ...string) error { return privileged(nil, "/usr/bin/systemctl", args...) }

func unitState(action, unit string) bool {
	return exec.Command("/usr/bin/systemctl", action, "--quiet", unit).Run() == nil
}

// Keep an applied fingerprint separate from the desired files. A process
// interrupted after rename but before reload must retry activation.
func activate(unit, fingerprint, action string, repair bool) error {
	stamp := filepath.Join(configDir, unit+".applied")
	want := []byte(fmt.Sprintf("%x\n", sha256.Sum256([]byte(fingerprint))))
	old, _ := os.ReadFile(stamp)
	if !unitState("is-enabled", unit) {
		if err := systemctl("enable", unit); err != nil {
			return err
		}
	}
	if !unitState("is-active", unit) {
		if err := systemctl("start", unit); err != nil {
			return fmt.Errorf("start %s (inspect journalctl -u %s): %w", unit, unit, err)
		}
	} else if repair || !bytes.Equal(old, want) {
		if err := systemctl(action, unit); err != nil {
			return err
		}
	} else {
		return nil
	}
	_, err := systemFile(stamp, want)
	return err
}

func ensureUnit(name, content string) (bool, error) {
	changed, err := systemFile("/etc/systemd/system/"+name+".service", []byte(content))
	if err != nil {
		return false, err
	}
	state, _ := exec.Command("/usr/bin/systemctl", "show", "-p", "NeedDaemonReload", "--value", name+".service").Output()
	if changed || strings.TrimSpace(string(state)) == "yes" {
		if err := systemctl("daemon-reload"); err != nil {
			return false, err
		}
	}
	return changed, nil
}

const dnsLinkScript = `#!/bin/sh
set -eu
device=jarvisdns0
if [ -e "/sys/class/net/$device" ]; then
    alias=$(cat "/sys/class/net/$device/ifalias")
    if [ "$alias" != jarvis-local-test ]; then
        # NetworkManager can recreate the dummy interface without its alias after reboot.
        if [ -z "$alias" ] && /usr/sbin/ip -o link show dev "$device" type dummy | grep -q . &&
           /usr/sbin/ip -o -4 addr show dev "$device" | grep -Fq ' inet 127.0.0.2/32 '; then
            /usr/sbin/ip link set dev "$device" alias jarvis-local-test
        else
            echo "Network interface $device already exists and belongs to another service" >&2
            exit 1
        fi
    fi
else
    /usr/sbin/ip link add name "$device" type dummy
    /usr/sbin/ip link set dev "$device" alias jarvis-local-test
fi
/usr/sbin/ip addr replace 127.0.0.2/32 scope global dev "$device"
/usr/sbin/ip link set "$device" up
/usr/bin/resolvectl default-route "$device" no
/usr/bin/resolvectl dns "$device" 127.0.0.2:1053
/usr/bin/resolvectl domain "$device" '~test'
/usr/bin/resolvectl dnssec "$device" no
/usr/bin/resolvectl dnsovertls "$device" no
`

const dnsUnit = `[Unit]
Description=Jarvis loopback DNS for .test
After=systemd-resolved.service NetworkManager.service
Requires=systemd-resolved.service
PartOf=systemd-resolved.service

[Service]
Type=exec
ExecStartPre=+/bin/sh /etc/jarvis/dns-link
ExecStart=/usr/sbin/dnsmasq --keep-in-foreground --conf-file=/dev/null --pid-file= --no-hosts --no-resolv --bind-interfaces --listen-address=127.0.0.2 --port=1053 --local=/test/ --address=/test/127.0.0.1
User=nobody
NoNewPrivileges=yes
Restart=on-failure
RestartSec=2

[Install]
WantedBy=multi-user.target
`

func dnsHealthy() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	name := fmt.Sprintf("jarvis-check-%x.test", time.Now().UnixNano())
	out, err := exec.CommandContext(ctx, "/usr/bin/getent", "ahostsv4", name).Output()
	words := strings.Fields(string(out))
	return err == nil && len(words) > 0 && words[0] == "127.0.0.1"
}

func linuxDNS(account, remoteDir string) error {
	unit := dnsUnit
	if remoteDir != "" {
		quote := func(path string) string { return strconv.Quote(strings.ReplaceAll(path, "%", "%%")) }
		unit = strings.Replace(unit, "--pid-file= ", quote("--pid-file="+filepath.Join(remoteDir, "dns.pid"))+" "+quote("--addn-hosts="+filepath.Join(remoteDir, "hosts"))+" ", 1)
		unit = strings.Replace(unit, "User=nobody", "User="+account, 1)
	}
	if _, err := systemFile(configDir+"/dns-link", []byte(dnsLinkScript)); err != nil {
		return err
	}
	if _, err := ensureUnit("jarvis-dns", unit); err != nil {
		return err
	}
	repair := unitState("is-active", "jarvis-dns") && !dnsHealthy()
	if err := activate("jarvis-dns", dnsLinkScript+unit, "restart", repair); err != nil {
		return err
	}
	for i := 0; i < 8; i++ {
		if dnsHealthy() {
			return nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	return fmt.Errorf("system resolver could not resolve jarvis-resolver-check.test to 127.0.0.1; inspect resolvectl status jarvisdns0 and journalctl -u jarvis-dns")
}

func linuxFPM(version, account string) error {
	pool := fmt.Sprintf(`[jarvis]
user = %[1]s
listen = %[2]s
listen.owner = %[1]s
listen.mode = 0600
pm = ondemand
pm.max_children = 8
pm.process_idle_timeout = 15s
`, account, socketPath(version))
	cfg := filepath.Join("/etc/php", version, "fpm/pool.d/jarvis.conf")
	configChanged, err := systemFile(cfg, []byte(pool))
	if err != nil {
		return err
	}
	if err := privileged(nil, "/usr/sbin/php-fpm"+version, "-t"); err != nil {
		return err
	}
	alive := func() bool {
		conn, err := net.DialTimeout("unix", socketPath(version), 300*time.Millisecond)
		if err != nil {
			return false
		}
		conn.Close()
		return true
	}
	repair := !alive()
	action := "reload"
	if repair && !configChanged {
		// A graceful reload inherits open socket FDs, including an unlinked one.
		if _, err := os.Stat(socketPath(version)); os.IsNotExist(err) {
			action = "restart"
		}
	}
	if err := activate("php"+version+"-fpm", pool, action, repair || configChanged); err != nil {
		return err
	}
	for i := 0; i < 30; i++ {
		if alive() {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return fmt.Errorf("PHP %s FPM did not create %s", version, socketPath(version))
}

const nginxHeader = `daemon off;
worker_processes 2;
pid nginx.pid;
error_log stderr warn;
events { worker_connections 512; }
http {
    include /etc/nginx/mime.types;
    default_type application/octet-stream;
    access_log off;
    client_body_temp_path client-body;
    proxy_temp_path proxy;
    fastcgi_temp_path fastcgi;
    uwsgi_temp_path uwsgi;
    scgi_temp_path scgi;
`

func servesRevision(revision string) bool {
	req, err := http.NewRequest(http.MethodHead, "http://127.0.0.1/", nil)
	if err != nil {
		return false
	}
	req.Host = "jarvis-status.invalid"
	req.Close = true
	client := http.Client{Timeout: time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode == http.StatusNoContent && resp.Header.Get("X-Jarvis-Revision") == revision
}

func linuxNginx(c Config, account string) error {
	sites, err := NginxSites(c, socketPath)
	if err != nil {
		return err
	}
	conf := nginxHeader + sites
	leaves := make(map[string][]byte)
	for _, s := range c.Sites {
		b, err := os.ReadFile(s.CertFile)
		if err != nil {
			return err
		}
		conf += fmt.Sprintf("# leaf %x\n", sha256.Sum256(b))
		block, _ := pem.Decode(b)
		if block == nil || block.Type != "CERTIFICATE" {
			return fmt.Errorf("invalid certificate at %s", s.CertFile)
		}
		leaves[s.Name] = block.Bytes
	}
	// A site can be removed or select another FPM pool without changing
	// any remaining certificate. A fresh request identifies the running config.
	revision := fmt.Sprintf("%x", sha256.Sum256([]byte(conf)))
	conf += fmt.Sprintf("server { listen 127.0.0.1:80; server_name jarvis-status.invalid; add_header X-Jarvis-Revision %s always; return 204; }\n}\n", revision)
	path := configDir + "/nginx.conf"
	// Validation and serving both run as the developer. Even at boot nginx
	// cannot interpret user paths, private keys or includes with root access.
	unit := fmt.Sprintf(`[Unit]
Description=Jarvis local development web server
After=local-fs.target

[Service]
Type=exec
User=%s
AmbientCapabilities=CAP_NET_BIND_SERVICE
CapabilityBoundingSet=CAP_NET_BIND_SERVICE
NoNewPrivileges=yes
RuntimeDirectory=jarvis-nginx
RuntimeDirectoryMode=0700
ExecStartPre=/usr/sbin/nginx -e stderr -p /run/jarvis-nginx/ -t -c /etc/jarvis/nginx.conf
ExecStart=/usr/sbin/nginx -e stderr -p /run/jarvis-nginx/ -c /etc/jarvis/nginx.conf
ExecReload=/bin/kill -HUP $MAINPID
Restart=on-failure
RestartSec=2

[Install]
WantedBy=multi-user.target
`, account)
	// Ubuntu nginx -t also attempts to bind its listeners. Give validation
	// the service's limited bind capability in a private loopback namespace.
	const candidate = configDir + "/nginx.candidate"
	if _, err := systemFile(candidate, []byte(conf)); err != nil {
		return err
	}
	if err := privileged(nil, "/usr/bin/systemd-run", "--quiet", "--wait", "--collect", "--pipe",
		"-p", "User="+account, "-p", "NoNewPrivileges=yes", "-p", "PrivateNetwork=yes",
		"-p", "AmbientCapabilities=CAP_NET_BIND_SERVICE", "-p", "CapabilityBoundingSet=CAP_NET_BIND_SERVICE",
		"-p", "RuntimeDirectory=jarvis-nginx-check",
		"/usr/sbin/nginx", "-e", "stderr", "-p", "/run/jarvis-nginx-check/", "-t", "-c", candidate); err != nil {
		return fmt.Errorf("validate nginx candidate: %w", err)
	}
	if !unitState("is-active", "jarvis-nginx") {
		for _, addr := range []string{"127.0.0.1:80", "127.0.0.1:443", "[::1]:80", "[::1]:443"} {
			conn, err := net.DialTimeout("tcp", addr, 250*time.Millisecond)
			if err == nil {
				conn.Close()
				return fmt.Errorf("%s is already serving connections; resolve the port conflict before starting Jarvis", addr)
			}
		}
	}
	configChanged, err := systemFile(path, []byte(conf))
	if err != nil {
		return err
	}
	unitChanged, err := ensureUnit("jarvis-nginx", unit)
	if err != nil {
		return err
	}
	action := "reload"
	if unitChanged {
		action = "restart"
	}
	if err := activate("jarvis-nginx", unit+conf, action, configChanged || !servesRevision(revision)); err != nil {
		return err
	}
	ready := false
	for i := 0; i < 30; i++ {
		if servesRevision(revision) {
			ready = true
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !ready {
		return fmt.Errorf("nginx did not activate its validated configuration; inspect journalctl -u jarvis-nginx")
	}
	// A successful HUP only acknowledges the signal. Wait until the new
	// workers actually present each desired leaf on a trusted TLS connection.
	if len(leaves) > 0 {
		bundle, err := os.ReadFile("/etc/ssl/certs/ca-certificates.crt")
		if err != nil {
			return err
		}
		roots := x509.NewCertPool()
		if !roots.AppendCertsFromPEM(bundle) {
			return fmt.Errorf("invalid Ubuntu CA bundle")
		}
		for name, want := range leaves {
			dialer := net.Dialer{Timeout: time.Second}
			var lastErr error
			for i := 0; i < 30; i++ {
				t, err := tls.DialWithDialer(&dialer, "tcp", "127.0.0.1:443", &tls.Config{ServerName: name, RootCAs: roots, MinVersion: tls.VersionTLS12})
				lastErr = err
				if err == nil {
					match := bytes.Equal(t.ConnectionState().PeerCertificates[0].Raw, want)
					t.Close()
					if match {
						break
					}
					lastErr = fmt.Errorf("previous leaf still served")
				}
				time.Sleep(100 * time.Millisecond)
			}
			if lastErr != nil {
				return fmt.Errorf("verify nginx TLS for %s: %w", name, lastErr)
			}
		}
		return nil
	}
	return nil
}

func Configure(c Config) error {
	account, err := user.Current()
	if err != nil {
		return err
	}
	if account.Uid == "0" || !regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_-]*$`).MatchString(account.Username) {
		return fmt.Errorf("invalid developer account %q", account.Username)
	}
	for _, v := range c.Versions {
		if !registry.Supported(v) {
			return fmt.Errorf("unsupported PHP branch %q", v)
		}
	}
	if _, err := NginxSites(c, socketPath); err != nil {
		return err
	}
	if err := linuxTrust(c.CACert); err != nil {
		return err
	}
	if err := linuxDNS(account.Username, c.RemoteDir); err != nil {
		return err
	}
	for _, v := range c.Versions {
		if err := linuxFPM(v, account.Username); err != nil {
			return err
		}
	}
	return linuxNginx(c, account.Username)
}

func RemoteService(executable, home, revision string, healthy func() bool) error {
	u, err := user.Current()
	if err != nil {
		return err
	}
	if !regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_-]*$`).MatchString(u.Username) {
		return fmt.Errorf("invalid developer account %q", u.Username)
	}
	quote := func(path string) string {
		return strconv.Quote(strings.NewReplacer("%", "%%", "$", "$$").Replace(path))
	}
	unit := fmt.Sprintf(`[Unit]
Description=Jarvis private environment connections
After=network.target

[Service]
Type=exec
User=%s
AmbientCapabilities=CAP_NET_BIND_SERVICE
CapabilityBoundingSet=CAP_NET_BIND_SERVICE
ExecStart=%s remote-agent %s
NoNewPrivileges=yes
Restart=always
RestartSec=2

[Install]
WantedBy=multi-user.target
`, u.Username, quote(executable), quote(home))
	changed, err := ensureUnit("jarvis-remote", unit)
	if err != nil {
		return err
	}
	return activate("jarvis-remote", unit+revision, "restart", changed || !healthy())
}

func DirectPorts(data, address string) error { return nil } // The service binds the selected address with CAP_NET_BIND_SERVICE.
