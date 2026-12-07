package remote

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"time"
)

var encoding = base64.RawURLEncoding

func fingerprint(der []byte) string {
	sum := sha256.Sum256(der)
	return encoding.EncodeToString(sum[:])
}

// The service publishes its certificate and private key together on first use.
func identity(dir string) (tls.Certificate, error) {
	path := filepath.Join(dir, "remote-identity.pem")
	b, err := os.ReadFile(path)
	if err == nil {
		return tls.X509KeyPair(b, b)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return tls.Certificate{}, err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return tls.Certificate{}, err
	}
	now := time.Now()
	template := x509.Certificate{SerialNumber: serial, NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(20, 0, 0), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth}}
	der, err := x509.CreateCertificate(rand.Reader, &template, &template, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, err
	}
	raw, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return tls.Certificate{}, err
	}
	b = bytes.Join([][]byte{pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: raw})}, nil)
	if err = writeFile(path, b); err != nil {
		return tls.Certificate{}, err
	}
	return tls.X509KeyPair(b, b)
}

type invitation struct {
	digest  string
	expires time.Time
}

func invite(pin string) (invitation, string, error) {
	var secret [24]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return invitation{}, "", err
	}
	value := encoding.EncodeToString(secret[:])
	return invitation{fingerprint([]byte(value)), time.Now().Add(10 * time.Minute)}, pin + "." + value, nil
}

func (i invitation) accepts(secret string) bool {
	return time.Now().Before(i.expires) && subtle.ConstantTimeCompare([]byte(i.digest), []byte(fingerprint([]byte(secret)))) == 1
}

func parseCode(code string) (pin, secret string, err error) {
	pin, secret, ok := strings.Cut(strings.TrimSpace(code), ".")
	a, e1 := encoding.DecodeString(pin)
	b, e2 := encoding.DecodeString(secret)
	if !ok || e1 != nil || len(a) != 32 || e2 != nil || len(b) != 24 {
		return "", "", errors.New("invalid pairing code")
	}
	return pin, secret, nil
}

// Validate a peer's public site authority before installing it in OS trust.
func PeerCA(authority string) (*x509.Certificate, error) {
	cert, err := ParseSavedAuthority(authority)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	if now.Before(cert.NotBefore) || !now.Before(cert.NotAfter) {
		return nil, errors.New("peer site authority is outside its validity period; check the clocks on both machines")
	}
	return cert, nil
}

// ParseSavedAuthority also accepts expired certificates so they can be removed from trust.
func ParseSavedAuthority(authority string) (*x509.Certificate, error) {
	b, rest := pem.Decode([]byte(authority))
	if b == nil || b.Type != "CERTIFICATE" || len(bytes.TrimSpace(rest)) != 0 {
		return nil, errors.New("invalid peer site authority")
	}
	c, err := x509.ParseCertificate(b.Bytes)
	if err != nil {
		return nil, err
	}
	if !c.IsCA || !c.MaxPathLenZero || c.CheckSignatureFrom(c) != nil || !c.PermittedDNSDomainsCritical || len(c.PermittedDNSDomains) != 1 || c.PermittedDNSDomains[0] != ".test" || len(c.ExtKeyUsage) != 1 || c.ExtKeyUsage[0] != x509.ExtKeyUsageServerAuth || len(c.UnknownExtKeyUsage) != 0 {
		return nil, errors.New("peer must provide a TLS authority restricted to .test")
	}
	v4, v6 := false, false
	for _, r := range c.ExcludedIPRanges {
		switch r.String() {
		case "0.0.0.0/0":
			v4 = true
		case "::/0":
			v6 = true
		}
	}
	if !v4 || !v6 {
		return nil, errors.New("peer site authority must exclude IP addresses")
	}
	return c, nil
}

func AuthorityID(authority string) string { return fingerprint([]byte(authority)) }
