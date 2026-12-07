// Package pki manages the developer's local certificate authority and site keys.
package pki

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"jarvis/internal/registry"
)

const renewBefore = 30 * 24 * time.Hour

type authority struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
	path string
}

func privateDir(path string) error {
	if err := os.MkdirAll(path, 0700); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a private directory", path)
	}
	if info.Mode().Perm() != 0700 {
		return os.Chmod(path, 0700)
	}
	return nil
}

// Keep issuance serialized even when callers use the PKI independently of the
// project registry. Closing the descriptor releases the lock after a crash.
func lock(dataDir string) (*os.File, error) {
	dir := filepath.Join(dataDir, "pki")
	if err := privateDir(dir); err != nil {
		return nil, err
	}
	f, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func atomicWrite(path string, data []byte, mode os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".pending-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if err := f.Chmod(mode); err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return err
	}
	return syncDirectory(filepath.Dir(path))
}

func syncDirectory(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

func newCertificate(fqdn string, ca *authority, now time.Time) ([]byte, []byte, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, nil, err
	}
	t := &x509.Certificate{
		SerialNumber:          serial.Add(serial, big.NewInt(1)),
		Subject:               pkix.Name{CommonName: fqdn},
		NotBefore:             now.Add(-5 * time.Minute),
		BasicConstraintsValid: true,
	}
	parent, signer := t, key
	if ca == nil {
		t.Subject.CommonName = "Jarvis Development CA " + serial.Text(16)
		t.IsCA, t.MaxPathLenZero = true, true
		t.PermittedDNSDomainsCritical = true
		t.PermittedDNSDomains = []string{".test"}
		for _, cidr := range []string{"0.0.0.0/0", "::/0"} {
			_, network, _ := net.ParseCIDR(cidr)
			t.ExcludedIPRanges = append(t.ExcludedIPRanges, network)
		}
		t.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
		t.KeyUsage = x509.KeyUsageCertSign | x509.KeyUsageCRLSign
		t.NotAfter = now.AddDate(10, 0, 0)
	} else {
		parent, signer = ca.cert, ca.key
		t.DNSNames = []string{fqdn}
		t.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
		t.KeyUsage = x509.KeyUsageDigitalSignature
		t.NotAfter = now.AddDate(0, 0, 90)
		if t.NotAfter.After(parent.NotAfter) {
			t.NotAfter = parent.NotAfter
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, t, parent, &key.PublicKey, signer)
	if err != nil {
		return nil, nil, err
	}
	private, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: private}), nil
}

// Publish both halves of a new identity together. An interrupted writer may
// leave a private staging directory, but never a partially published pair.
func writePair(parent, prefix string, cert, key []byte) (string, error) {
	dir, err := os.MkdirTemp(parent, prefix)
	if err != nil {
		return "", err
	}
	if err := atomicWrite(filepath.Join(dir, "key.pem"), key, 0600); err != nil {
		os.RemoveAll(dir)
		return "", err
	}
	if err := atomicWrite(filepath.Join(dir, "cert.pem"), cert, 0644); err != nil {
		os.RemoveAll(dir)
		return "", err
	}
	return dir, nil
}

func readPair(dir string) (*x509.Certificate, *ecdsa.PrivateKey, []byte, error) {
	info, err := os.Lstat(dir)
	if err != nil {
		return nil, nil, nil, err
	}
	if !info.IsDir() {
		return nil, nil, nil, fmt.Errorf("invalid certificate directory %s", dir)
	}
	if err := privateDir(dir); err != nil {
		return nil, nil, nil, err
	}
	certPath, keyPath := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	for _, path := range []string{certPath, keyPath} {
		info, err := os.Lstat(path)
		if err != nil {
			return nil, nil, nil, err
		}
		if !info.Mode().IsRegular() {
			return nil, nil, nil, fmt.Errorf("expected a regular file at %s", path)
		}
		if path == keyPath && info.Mode().Perm() != 0600 {
			if err := os.Chmod(path, 0600); err != nil {
				return nil, nil, nil, err
			}
		}
	}
	certPEM, err := os.ReadFile(certPath)
	if err != nil {
		return nil, nil, nil, err
	}
	keyPEM, err := os.ReadFile(keyPath)
	if err != nil {
		return nil, nil, nil, err
	}
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, nil, nil, err
	}
	key, ok := pair.PrivateKey.(*ecdsa.PrivateKey)
	if !ok || len(pair.Certificate) != 1 {
		return nil, nil, nil, fmt.Errorf("unexpected key or certificate chain at %s", dir)
	}
	cert, err := x509.ParseCertificate(pair.Certificate[0])
	return cert, key, certPEM, err
}

func loadAuthority(dataDir string, now time.Time) (*authority, error) {
	root := filepath.Join(dataDir, "pki")
	dir := filepath.Join(root, "authority")
	// This separate public copy is passed to the OS trust store. Its presence
	// also detects loss of the complete private authority directory.
	publicPath := filepath.Join(dataDir, "ca.crt")
	_, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		if _, err := os.Lstat(publicPath); !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("existing CA at %s has lost its authority directory; restore %s from backup", publicPath, dir)
		}
		if _, err := os.Lstat(filepath.Join(root, "sites")); !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("existing site keys have lost their CA; restore %s from backup", dir)
		}
		cert, key, err := newCertificate("", nil, now)
		if err != nil {
			return nil, err
		}
		stage, err := writePair(root, ".authority-", cert, key)
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(stage)
		if err := os.Rename(stage, dir); err != nil {
			return nil, err
		}
		if err := syncDirectory(root); err != nil {
			return nil, err
		}
		fmt.Fprintln(os.Stderr, "Created local development CA in", dir)
	} else if err != nil {
		return nil, err
	}
	if err := privateDir(dir); err != nil {
		return nil, err
	}

	// If only the private directory's certificate was removed, its public
	// copy is sufficient to recover it after checking the original key.
	privateCert := filepath.Join(dir, "cert.pem")
	if _, err := os.Lstat(privateCert); errors.Is(err, os.ErrNotExist) {
		pub, pubErr := os.ReadFile(publicPath)
		key, keyErr := os.ReadFile(filepath.Join(dir, "key.pem"))
		if pubErr == nil && keyErr == nil {
			if _, err := tls.X509KeyPair(pub, key); err == nil {
				if err := atomicWrite(privateCert, pub, 0644); err != nil {
					return nil, err
				}
			}
		}
	}
	cert, key, certPEM, err := readPair(dir)
	if err != nil {
		return nil, fmt.Errorf("cannot use existing CA at %s; restore its original certificate and key from backup: %w", dir, err)
	}
	if !cert.IsCA || cert.CheckSignatureFrom(cert) != nil || now.Before(cert.NotBefore) || !cert.NotAfter.After(now.Add(renewBefore)) {
		return nil, fmt.Errorf("CA at %s is invalid or near expiry; check the clock and arrange explicit CA recovery", dir)
	}
	public, err := os.ReadFile(publicPath)
	switch {
	case errors.Is(err, os.ErrNotExist):
		if err := atomicWrite(publicPath, certPEM, 0644); err != nil {
			return nil, err
		}
	case err != nil:
		return nil, err
	case !bytes.Equal(public, certPEM):
		return nil, fmt.Errorf("public CA %s differs from %s; restore the original CA before continuing", publicPath, dir)
	}
	return &authority{cert: cert, key: key, path: publicPath}, nil
}

func EnsureAuthority(dataDir string) (string, error) {
	f, err := lock(dataDir)
	if err != nil {
		return "", err
	}
	defer f.Close()
	ca, err := loadAuthority(dataDir, time.Now())
	if err != nil {
		return "", err
	}
	return ca.path, nil
}

func healthyLeaf(dir, fqdn string, ca *authority, now time.Time) bool {
	cert, _, _, err := readPair(dir)
	if err != nil || cert.IsCA || !cert.NotAfter.After(now.Add(renewBefore)) ||
		len(cert.DNSNames) != 1 || cert.DNSNames[0] != fqdn {
		return false
	}
	roots := x509.NewCertPool()
	roots.AddCert(ca.cert)
	_, err = cert.Verify(x509.VerifyOptions{Roots: roots, CurrentTime: now, DNSName: fqdn})
	return err == nil
}

func EnsureSite(dataDir, fqdn string) (string, string, error) {
	name, err := registry.Name(fqdn)
	if err != nil || name+".test" != fqdn {
		return "", "", fmt.Errorf("invalid local site name %q", fqdn)
	}
	f, err := lock(dataDir)
	if err != nil {
		return "", "", err
	}
	defer f.Close()
	now := time.Now()
	ca, err := loadAuthority(dataDir, now)
	if err != nil {
		return "", "", err
	}
	sites := filepath.Join(dataDir, "pki", "sites")
	if err := privateDir(sites); err != nil {
		return "", "", err
	}
	dir := filepath.Join(sites, fqdn)
	if err := privateDir(dir); err != nil {
		return "", "", err
	}
	current := filepath.Join(dir, "current")
	raw, err := os.ReadFile(current)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", "", err
	}
	generation := string(raw)
	active := filepath.Join(dir, generation)
	if !validGeneration(generation) || !healthyLeaf(active, fqdn, ca, now) {
		cert, key, err := newCertificate(fqdn, ca, now)
		if err != nil {
			return "", "", err
		}
		active, err = writePair(dir, "leaf-", cert, key)
		if err != nil {
			return "", "", err
		}
		if err := atomicWrite(current, []byte(filepath.Base(active)), 0600); err != nil {
			return "", "", err
		}
		fmt.Fprintln(os.Stderr, "Issued site certificate for", fqdn)
	}
	// A new path makes the Nginx configuration change on renewal. Keep the
	// previous pair usable until the service has accepted the new configuration.
	return filepath.Join(active, "cert.pem"), filepath.Join(active, "key.pem"), nil
}

func validGeneration(s string) bool {
	return strings.HasPrefix(s, "leaf-") && len(s) > len("leaf-") && s == filepath.Base(s)
}
