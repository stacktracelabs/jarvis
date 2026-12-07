// Package host connects the project registry to native services on the local OS.
package host

// Site describes one fully resolved web server route. Name includes the .test suffix.
type Site struct {
	Name     string
	Root     string
	PHP      string
	CertFile string
	KeyFile  string
}

// Config contains the complete desired configuration for this developer's stack.
// Versions contains every installed PHP branch, including branches without sites.
type Config struct {
	Versions  []string
	Sites     []Site
	CACert    string
	RemoteDir string
}
