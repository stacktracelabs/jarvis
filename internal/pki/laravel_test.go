package pki

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLaravelCertificateDiscovery(t *testing.T) {
	home, data := t.TempDir(), t.TempDir()
	crt, _, err := EnsureSite(data, "shop.test")
	if err != nil {
		t.Fatal(err)
	}
	sites := map[string]string{"shop.test": filepath.Dir(crt)}
	for range 2 {
		if err := PublishLaravelCertificates(home, data, sites); err != nil {
			t.Fatal(err)
		}
	}
	dir := filepath.Join(home, ".config", "valet", "Certificates")
	for ext, base := range map[string]string{".crt": "cert.pem", ".key": "key.pem"} {
		got, err := os.Readlink(filepath.Join(dir, "shop.test"+ext))
		if err != nil || got != filepath.Join(sites["shop.test"], base) {
			t.Fatal(got, err)
		}
	}
	if err = PublishLaravelCertificates(home, data, nil); err != nil {
		t.Fatal(err)
	}
	foreign := filepath.Join(dir, "shop.test.key")
	if err = os.WriteFile(foreign, []byte("existing key"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = PublishLaravelCertificates(home, data, sites); err == nil {
		t.Fatal("overwrote a foreign key")
	}
	b, err := os.ReadFile(foreign)
	if err != nil || string(b) != "existing key" {
		t.Fatal(string(b), err)
	}
}
