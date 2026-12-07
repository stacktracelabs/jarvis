package host

import (
	"bytes"
	"crypto/sha256"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func linuxTrust(ca string) error {
	return linuxTrustAt(ca, "/usr/local/share/ca-certificates/jarvis-local.crt", false)
}
func PeerTrust(ca, id string, remove bool) error {
	return linuxTrustAt(ca, "/usr/local/share/ca-certificates/jarvis-peer-"+id+".crt", remove)
}
func linuxTrustAt(ca, anchor string, remove bool) error {
	data, err := os.ReadFile(ca)
	if err != nil {
		return err
	}
	block, rest := pem.Decode(data)
	if block == nil || block.Type != "CERTIFICATE" || len(bytes.TrimSpace(rest)) != 0 {
		return fmt.Errorf("invalid CA certificate %s", ca)
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return err
	}
	if !cert.IsCA || cert.CheckSignatureFrom(cert) != nil {
		return fmt.Errorf("invalid self-signed CA in %s", ca)
	}

	previous, err := os.ReadFile(anchor)
	if err == nil && !bytes.Equal(data, previous) {
		return fmt.Errorf("the installed CA at %s differs from %s; restore the original authority or explicitly remove its trust before replacing it", anchor, ca)
	}
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if remove {
		if err == nil {
			if err := privileged(nil, "/bin/rm", "--", anchor); err != nil {
				return err
			}
		}
		if err := privileged(nil, "/usr/sbin/update-ca-certificates"); err != nil {
			return err
		}
	} else {
		changed, err := systemFile(anchor, data)
		if err != nil {
			return err
		}
		verify := func() error {
			return exec.Command("/usr/bin/openssl", "verify", "-CAfile", "/etc/ssl/certs/ca-certificates.crt", ca).Run()
		}
		if changed || verify() != nil {
			if err := privileged(nil, "/usr/sbin/update-ca-certificates"); err != nil {
				return err
			}
			if err := verify(); err != nil {
				return fmt.Errorf("system CA bundle does not trust %s: %w", ca, err)
			}
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	// Chromium's shared user database, plus Firefox and Chromium Snap's
	// confined profiles. Work as the developer so profile files stay theirs.
	dbs := []string{filepath.Join(home, ".pki/nssdb")}
	if _, err := os.Stat(filepath.Join(home, "snap/chromium/current")); err == nil {
		dbs = append(dbs, filepath.Join(home, "snap/chromium/current/.pki/nssdb"))
	}
	for _, root := range []string{".mozilla/firefox", "snap/firefox/common/.mozilla/firefox"} {
		dir := filepath.Join(home, root)
		entries, err := os.ReadDir(dir)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			profile := filepath.Join(dir, e.Name())
			_, dbErr := os.Stat(filepath.Join(profile, "cert9.db"))
			_, prefErr := os.Stat(filepath.Join(profile, "prefs.js"))
			if dbErr == nil || prefErr == nil || strings.Contains(e.Name(), ".default") {
				dbs = append(dbs, profile)
			}
		}
	}
	name := fmt.Sprintf("Jarvis Local CA %x", sha256.Sum256(cert.Raw))
	for _, db := range dbs {
		if remove {
			if exec.Command("/usr/bin/certutil", "-d", "sql:"+db, "-L", "-n", name).Run() == nil {
				if err := exec.Command("/usr/bin/certutil", "-d", "sql:"+db, "-D", "-n", name).Run(); err != nil {
					return err
				}
			}
			continue
		}
		if err := os.MkdirAll(db, 0700); err != nil {
			return err
		}
		run := func(args ...string) error {
			cmd := exec.Command("/usr/bin/certutil", append([]string{"-d", "sql:" + db}, args...)...)
			out, err := cmd.CombinedOutput()
			if err != nil {
				return fmt.Errorf("certutil %s: %w: %s", db, err, out)
			}
			return nil
		}
		if _, err := os.Stat(filepath.Join(db, "cert9.db")); os.IsNotExist(err) {
			if err := run("-N", "--empty-password"); err != nil {
				return err
			}
		}
		if out, err := exec.Command("/usr/bin/certutil", "-d", "sql:"+db, "-L").Output(); err == nil {
			found := false
			for _, line := range strings.Split(string(out), "\n") {
				trust, ok := strings.CutPrefix(line, name)
				if ok && strings.TrimSpace(trust) == "C,," {
					found = true
				}
			}
			if found {
				continue
			}
		}
		if err := run("-A", "-n", name, "-t", "C,,", "-i", ca); err != nil {
			return err
		}
		fmt.Fprintln(os.Stderr, "Trusted development CA in", db)
	}
	return nil
}
