package pki

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func contents(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestSiteCertificateLifecycle(t *testing.T) {
	dir := t.TempDir()
	const fqdn = "worktree.test"
	cert, key, err := EnsureSite(dir, fqdn)
	if err != nil {
		t.Fatal(err)
	}
	caPath, err := EnsureAuthority(dir)
	if err != nil {
		t.Fatal(err)
	}
	anchor := contents(t, caPath)
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(anchor) {
		t.Fatal("invalid CA")
	}
	pair, err := tls.LoadX509KeyPair(cert, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots, DNSName: fqdn}); err != nil {
		t.Fatal(err)
	}
	if len(leaf.DNSNames) != 1 || leaf.DNSNames[0] != fqdn || leaf.VerifyHostname("elsewhere.test") == nil {
		t.Fatal("unexpected SAN")
	}
	for _, p := range []string{key, filepath.Join(dir, "pki", "authority", "key.pem")} {
		info, err := os.Stat(p)
		if err != nil || info.Mode().Perm() != 0600 {
			t.Fatalf("private key permissions at %s: %v %v", p, info, err)
		}
	}
	same, _, err := EnsureSite(dir, fqdn)
	if err != nil || same != cert {
		t.Fatalf("healthy leaf changed: %s %v", same, err)
	}
	other, _, err := EnsureSite(dir, "another.test")
	if err != nil || bytes.Equal(contents(t, other), contents(t, cert)) {
		t.Fatalf("site certificate isolation: %v", err)
	}
	for _, part := range []string{"cert.pem", "key.pem"} {
		if err := os.Remove(filepath.Join(filepath.Dir(cert), part)); err != nil {
			t.Fatal(err)
		}
		next, _, err := EnsureSite(dir, fqdn)
		if err != nil || next == cert {
			t.Fatalf("missing %s: %v", part, err)
		}
		cert = next
	}
	ca, err := loadAuthority(dir, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	// Issue a correctly signed pair which has seven days of validity left.
	nearCert, nearKey, err := newCertificate(fqdn, ca, time.Now().AddDate(0, 0, -83))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cert, nearCert, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(cert), "key.pem"), nearKey, 0600); err != nil {
		t.Fatal(err)
	}
	next, _, err := EnsureSite(dir, fqdn)
	if err != nil || next == cert || !bytes.Equal(anchor, contents(t, caPath)) {
		t.Fatalf("renewal: %s %v", next, err)
	}
}

func TestAuthorityRecoveryPreservesIdentity(t *testing.T) {
	for _, damage := range []string{"missing key", "invalid key", "mismatched key", "missing authority"} {
		t.Run(damage, func(t *testing.T) {
			dir := t.TempDir()
			ca, err := EnsureAuthority(dir)
			if err != nil {
				t.Fatal(err)
			}
			original := contents(t, ca)
			private := filepath.Join(dir, "pki", "authority")
			key := filepath.Join(private, "key.pem")
			switch damage {
			case "missing key":
				err = os.Remove(key)
			case "invalid key":
				err = os.WriteFile(key, []byte("broken"), 0600)
			case "mismatched key":
				_, other, e := newCertificate("", nil, time.Now())
				if e != nil {
					t.Fatal(e)
				}
				err = os.WriteFile(key, other, 0600)
			case "missing authority":
				err = os.RemoveAll(private)
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err := EnsureAuthority(dir); err == nil {
				t.Fatal("replaced lost CA")
			}
			if _, _, err := EnsureSite(dir, "a.test"); err == nil {
				t.Fatal("issued from lost CA")
			}
			if !bytes.Equal(original, contents(t, ca)) {
				t.Fatal("published CA changed")
			}
		})
	}
}

func TestPublicCertificateRepairAndConcurrentIssuance(t *testing.T) {
	dir := t.TempDir()
	ca, err := EnsureAuthority(dir)
	if err != nil {
		t.Fatal(err)
	}
	old := contents(t, ca)
	for _, path := range []string{ca, filepath.Join(dir, "pki", "authority", "cert.pem")} {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if _, err := EnsureAuthority(dir); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(contents(t, path), old) {
			t.Fatal("certificate identity changed")
		}
	}
	var wg sync.WaitGroup
	paths := make([]string, 8)
	for i := range paths {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			path, _, err := EnsureSite(dir, "one.test")
			if err != nil {
				t.Errorf("concurrent issuance: %v", err)
			}
			paths[i] = path
		}(i)
	}
	wg.Wait()
	for _, path := range paths {
		if path == "" || path != paths[0] {
			t.Fatalf("divergent generations: %v", paths)
		}
	}
}
