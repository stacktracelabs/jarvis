package host

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"jarvis/internal/registry"
)

// nginxPath quotes one literal path. Nginx still expands variables inside
// quoted root, upstream, and certificate directives.
func nginxPath(path string) (string, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || path == "/" ||
		strings.Contains(path, "$") || strings.IndexFunc(path, unicode.IsControl) >= 0 {
		return "", fmt.Errorf("unsupported nginx path %q: use an absolute, clean path without control characters or dollar signs", path)
	}
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(path) + `"`, nil
}

// NginxSites renders a complete set of server blocks inside an http context.
func NginxSites(c Config, socketPath func(string) string) (string, error) {
	return renderSites(c, socketPath, listeners{
		http:       []string{"127.0.0.1:80", "[::1]:80"},
		https:      []string{"127.0.0.1:443", "[::1]:443"},
		serverAddr: "$server_addr", serverPort: "$server_port", remoteAddr: "$remote_addr",
	})
}

// NginxUnixSites accepts streams from the loopback-only macOS port forwarder.
func NginxUnixSites(c Config, socketPath func(string) string, httpSocket, httpsSocket string) (string, error) {
	if httpSocket == httpsSocket {
		return "", fmt.Errorf("HTTP and HTTPS require distinct sockets")
	}
	http, err := nginxUnix(httpSocket)
	if err != nil {
		return "", err
	}
	https, err := nginxUnix(httpsSocket)
	if err != nil {
		return "", err
	}
	return renderSites(c, socketPath, listeners{
		http: []string{http}, https: []string{https},
		serverAddr: "127.0.0.1", serverPort: "443", remoteAddr: "127.0.0.1",
	})
}

func nginxUnix(path string) (string, error) {
	q, err := nginxPath(path)
	if err != nil {
		return "", err
	}
	return `"unix:` + q[1:], nil
}

type listeners struct {
	http, https                        []string
	serverAddr, serverPort, remoteAddr string
}

func listen(addresses []string, options string) string {
	var out strings.Builder
	for _, address := range addresses {
		fmt.Fprintf(&out, "    listen %s%s;\n", address, options)
	}
	return out.String()
}

func renderSites(c Config, socketPath func(string) string, l listeners) (string, error) {
	var out strings.Builder
	// A 63-byte registration followed by ".test" exceeds Nginx's default
	// hash bucket on common platforms. Jarvis owns the full http context.
	out.WriteString("server_names_hash_bucket_size 128;\n")
	fmt.Fprintf(&out, `server {
%s    server_name "";
    return 444;
}
server {
%s    ssl_reject_handshake on;
    server_name "";
    return 444;
}
`, listen(l.http, " default_server"), listen(l.https, " ssl default_server"))
	seen := map[string]bool{}
	for _, s := range c.Sites {
		name, err := registry.Name(s.Name)
		if err != nil || name+".test" != s.Name || seen[s.Name] {
			return "", fmt.Errorf("invalid or duplicate nginx server name %q", s.Name)
		}
		seen[s.Name] = true
		if !registry.Supported(s.PHP) || !slices.Contains(c.Versions, s.PHP) || socketPath == nil {
			return "", fmt.Errorf("missing PHP-FPM configuration for %s (PHP %s)", s.Name, s.PHP)
		}
		root, err := nginxPath(s.Root)
		if err != nil {
			return "", err
		}
		cert, err := nginxPath(s.CertFile)
		if err != nil {
			return "", err
		}
		key, err := nginxPath(s.KeyFile)
		if err != nil {
			return "", err
		}
		socket, err := nginxUnix(socketPath(s.PHP))
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&out, `server {
%[6]s    server_name %[1]s;
    return 301 https://%[1]s$request_uri;
}
server {
%[7]s    server_name %[1]s;
    if ($http_host = "") { return 444; }
    if ($host != %[1]s) { return 444; }
    ssl_certificate %[2]s;
    ssl_certificate_key %[3]s;
    root %[4]s;
    index index.php index.html;
    location ~ /\. { return 404; }
    location = /index.php {
        try_files /index.php =404;
        fastcgi_pass %[5]s;
        fastcgi_param SCRIPT_FILENAME $document_root/index.php;
        fastcgi_param SCRIPT_NAME /index.php;
        fastcgi_param REQUEST_METHOD $request_method;
        fastcgi_param QUERY_STRING $query_string;
        fastcgi_param REQUEST_URI $request_uri;
        fastcgi_param DOCUMENT_URI $document_uri;
        fastcgi_param DOCUMENT_ROOT $document_root;
        fastcgi_param SERVER_PROTOCOL $server_protocol;
        fastcgi_param REQUEST_SCHEME https;
        fastcgi_param HTTPS on;
        fastcgi_param GATEWAY_INTERFACE CGI/1.1;
        fastcgi_param SERVER_SOFTWARE nginx/$nginx_version;
        fastcgi_param SERVER_ADDR %[8]s;
        fastcgi_param SERVER_PORT %[9]s;
        fastcgi_param SERVER_NAME $server_name;
        fastcgi_param REMOTE_ADDR %[10]s;
        fastcgi_param REMOTE_PORT $remote_port;
        fastcgi_param CONTENT_TYPE $content_type;
        fastcgi_param CONTENT_LENGTH $content_length;
        fastcgi_param REDIRECT_STATUS 200;
        fastcgi_param HTTP_PROXY "";
    }
    location ~* \.(?:php[0-9]*|phtml|phar)(?:/|$) { return 404; }
    location / { try_files $uri $uri/ /index.php?$query_string; }
}
`, s.Name, cert, key, root, socket, listen(l.http, ""), listen(l.https, " ssl"), l.serverAddr, l.serverPort, l.remoteAddr)
	}
	return out.String(), nil
}
