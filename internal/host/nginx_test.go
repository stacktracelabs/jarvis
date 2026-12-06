package host

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"jarvis/internal/pki"
)

func sampleSites() Config {
	return Config{Versions: []string{"8.4", "8.5"}, Sites: []Site{
		{Name: "alpha.test", PHP: "8.5", Root: `/Projects/A "quoted" #1/public`, CertFile: "/keys/a.pem", KeyFile: "/keys/a.key"},
		{Name: "beta.test", PHP: "8.4", Root: "/Projects/b/public", CertFile: "/keys/b.pem", KeyFile: "/keys/b.key"},
	}}
}

func fpmPath(v string) string { return "/sockets/php-" + v + ".sock" }

func TestNginxLocalRoutes(t *testing.T) {
	conf, err := NginxSites(sampleSites(), fpmPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{
		"listen 127.0.0.1:80 default_server;", "listen [::1]:443 ssl default_server;",
		"ssl_reject_handshake on;", "return 301 https://beta.test$request_uri;",
		`root "/Projects/A \"quoted\" #1/public";`, `fastcgi_pass "unix:/sockets/php-8.5.sock";`,
		`fastcgi_pass "unix:/sockets/php-8.4.sock";`, "location = /index.php {",
		"fastcgi_param SCRIPT_FILENAME $document_root/index.php;", `location ~ /\. { return 404; }`,
		"fastcgi_param SERVER_PORT $server_port;",
	} {
		if !strings.Contains(conf, line) {
			t.Errorf("missing %q", line)
		}
	}
	if strings.Contains(conf, "include ") || strings.Count(conf, "fastcgi_pass ") != 2 {
		t.Fatal("unexpected include or PHP handler")
	}
}

func TestNginxUnixRoutes(t *testing.T) {
	conf, err := NginxUnixSites(sampleSites(), fpmPath, "/sockets/http sock", "/sockets/https sock")
	if err != nil {
		t.Fatal(err)
	}
	for _, expectation := range []struct {
		line  string
		count int
	}{
		{`listen "unix:/sockets/http sock" default_server;`, 1},
		{`listen "unix:/sockets/https sock" ssl default_server;`, 1},
		{`listen "unix:/sockets/http sock";`, 2},
		{`listen "unix:/sockets/https sock" ssl;`, 2},
		{"fastcgi_param SERVER_PORT 443;", 2}, {"fastcgi_param SERVER_ADDR 127.0.0.1;", 2},
		{"fastcgi_param REMOTE_ADDR 127.0.0.1;", 2}, {"listen 127.", 0}, {"listen [", 0},
	} {
		if n := strings.Count(conf, expectation.line); n != expectation.count {
			t.Errorf("%s count=%d, want %d", expectation.line, n, expectation.count)
		}
	}
}

func TestNginxRejectsInvalidConfig(t *testing.T) {
	for _, mutate := range []func(*Config){
		func(c *Config) { c.Sites[0].Root = "/a/$root" },
		func(c *Config) { c.Sites[0].CertFile = "/a\nb" },
		func(c *Config) { c.Sites[0].KeyFile = "relative" },
		func(c *Config) { c.Sites[0].Name = "*.test" },
		func(c *Config) { c.Sites[0].Name = c.Sites[1].Name },
		func(c *Config) { c.Sites[0].PHP = "7.4" },
	} {
		c := sampleSites()
		mutate(&c)
		if conf, err := NginxSites(c, fpmPath); err == nil || conf != "" {
			t.Fatal("accepted invalid configuration")
		}
	}
	if _, err := NginxUnixSites(Config{}, nil, "/sock", "/sock"); err == nil {
		t.Fatal("accepted conflicting sockets")
	}
}

// Use a guest's installed Nginx parser, its TLS library and actual leaf files.
// Validation uses only the fixture's prefix and Unix listeners.
func TestGuestNginxValidatesGeneratedSites(t *testing.T) {
	bin, err := exec.LookPath("nginx")
	if err != nil {
		bin, err = exec.LookPath("/usr/sbin/nginx")
	}
	if err != nil {
		t.Skip("requires Nginx in the guest")
	}
	// Keep fixture socket names within sockaddr_un even with a long TMPDIR.
	dir, err := os.MkdirTemp("/tmp", "jarvis-nginx-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	cfg := sampleSites()
	cfg.Sites[0].Name = strings.Repeat("a", 63) + ".test"
	for i, s := range cfg.Sites {
		cert, key, err := pki.EnsureSite(dir, s.Name)
		if err != nil {
			t.Fatal(err)
		}
		cfg.Sites[i].CertFile = cert
		cfg.Sites[i].KeyFile = key
	}
	sites, err := NginxUnixSites(cfg, fpmPath, filepath.Join(dir, "http.sock"), filepath.Join(dir, "https.sock"))
	if err != nil {
		t.Fatal(err)
	}
	conf := "error_log stderr;\npid nginx.pid;\nevents {}\nhttp {\naccess_log off;\nclient_body_temp_path body;\nproxy_temp_path proxy;\nfastcgi_temp_path fastcgi;\nuwsgi_temp_path uwsgi;\nscgi_temp_path scgi;\n" + sites + "}\n"
	path := filepath.Join(dir, "nginx.conf")
	if err := os.WriteFile(path, []byte(conf), 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(bin, "-e", "stderr", "-p", dir+"/", "-c", path, "-t").CombinedOutput(); err != nil {
		t.Fatalf("nginx -t: %v\n%s", err, out)
	}
}
