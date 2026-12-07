package host

import (
	"bytes"
	"crypto/sha1"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

const (
	macDB       = "/private/var/db/jarvis"
	macRun      = macDB + "/run"
	macResolver = "/private/etc/resolver"
	macDaemons  = "/Library/LaunchDaemons"
)

func secureRootDir(path string) error {
	for dir := path; dir != "/"; dir = filepath.Dir(dir) {
		fi, err := os.Lstat(dir)
		if err != nil {
			return err
		}
		if !fi.IsDir() || fi.Sys().(*syscall.Stat_t).Uid != 0 || fi.Mode().Perm()&0022 != 0 {
			return fmt.Errorf("unsafe system directory %s: expected a root-owned directory writable only by root", dir)
		}
	}
	return nil
}

func ensureRootDir(path string) error {
	if err := secureRootDir(filepath.Dir(path)); err != nil {
		return err
	}
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		if err := adminMac(nil, "/bin/mkdir", "-m", "0755", path); err != nil {
			return err
		}
	}
	return secureRootDir(path)
}

// Only root-owned directories receive privileged writes. Stream already-read
// bytes into a root-created temporary file, then publish it without following
// a developer-supplied path. A first installation uses link(2) for exclusivity.
func putRootFile(path string, data, marker []byte) (bool, error) {
	if err := secureRootDir(filepath.Dir(path)); err != nil {
		return false, err
	}
	action := "create"
	fi, err := os.Lstat(path)
	switch {
	case err == nil:
		if !fi.Mode().IsRegular() || fi.Sys().(*syscall.Stat_t).Uid != 0 || fi.Mode().Perm()&0022 != 0 {
			return false, fmt.Errorf("refusing unsafe existing system file %s", path)
		}
		old, err := os.ReadFile(path)
		if err != nil {
			return false, err
		}
		if bytes.Equal(old, data) {
			return false, nil
		}
		if len(marker) == 0 || !bytes.HasPrefix(old, marker) {
			return false, fmt.Errorf("refusing to replace foreign state at %s", path)
		}
		action = "replace"
	case !errors.Is(err, os.ErrNotExist):
		return false, err
	}
	const publish = `set -eu
umask 077
tmp=$(/usr/bin/mktemp "${1%/*}/.jarvis.XXXXXXXX")
trap '/bin/rm -f "$tmp"' EXIT
/bin/cat > "$tmp"
/bin/chmod 0644 "$tmp"
if [ "$2" = create ]; then /bin/ln "$tmp" "$1"; else /bin/mv -f "$tmp" "$1"; fi`
	if err := adminMac(bytes.NewReader(data), "/bin/sh", "-c", publish, "jarvis", path, action); err != nil {
		return false, err
	}
	fmt.Fprintln(os.Stderr, "Updated", path)
	return true, nil
}

func ownMacState(u *user.User) error {
	if err := ensureRootDir(macDB); err != nil {
		return err
	}
	owner := filepath.Join(macDB, "owner")
	if _, err := os.Lstat(owner); errors.Is(err, os.ErrNotExist) {
		entries, err := os.ReadDir(macDB)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if !strings.HasPrefix(e.Name(), ".jarvis.") {
				return fmt.Errorf("refusing unclaimed installation at %s; inspect its missing owner record", macDB)
			}
		}
	}
	if _, err := putRootFile(owner, []byte(u.Uid+"\n"), nil); err != nil {
		return fmt.Errorf("verify Jarvis installation owner: %w", err)
	}
	return nil
}

func ensureMacRuntime(u *user.User) error {
	if err := ownMacState(u); err != nil {
		return err
	}
	fi, err := os.Lstat(macRun)
	if errors.Is(err, os.ErrNotExist) {
		if err := adminMac(nil, "/usr/bin/install", "-d", "-m", "0700", "-o", u.Uid, "-g", u.Gid, macRun); err != nil {
			return err
		}
		fi, err = os.Lstat(macRun)
	}
	if err != nil {
		return err
	}
	if !fi.IsDir() || strconv.FormatUint(uint64(fi.Sys().(*syscall.Stat_t).Uid), 10) != u.Uid || fi.Mode().Perm() != 0700 {
		return fmt.Errorf("expected a private runtime directory owned by %s at %s", u.Username, macRun)
	}
	return nil
}

// PHP uses Homebrew OpenSSL. Refresh its system-derived CA bundle when TLS trust changes.
func syncBrewTrust(path string, present bool) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	matches := func() bool {
		bundle, err := os.ReadFile(filepath.Join(brewPrefix(), "etc", "ca-certificates", "cert.pem"))
		return err == nil && bytes.Contains(bundle, bytes.TrimSpace(data)) == present
	}
	if matches() {
		return nil
	}
	u, err := developer()
	if err != nil {
		return err
	}
	if err = runMac(brewCommand(u, filepath.Join(brewPrefix(), "bin", "brew"), "postinstall", "ca-certificates")); err != nil {
		return err
	}
	if !matches() {
		return fmt.Errorf("Homebrew TLS trust bundle does not reflect the keychain entry for %s", path)
	}
	return nil
}
func macTrust(path string) error { return macTrustAt(path, macDB+"/authority.pem") }
func PeerTrust(path, id string, remove bool) error {
	ca := macDB + "/peer-" + id + ".pem"
	if !remove {
		return macTrustAt(path, ca)
	}
	if _, err := os.Stat(ca); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	const keychain = "/Library/Keychains/System.keychain"
	out, err := exec.Command("/usr/bin/security", "find-certificate", "-a", "-Z", keychain).Output()
	if err != nil {
		return err
	}
	if strings.Contains(strings.ToUpper(string(out)), strings.ToUpper(id)) {
		if err := adminMac(nil, "/usr/bin/security", "delete-certificate", "-t", "-Z", id, keychain); err != nil {
			return err
		}
	}
	if err := syncBrewTrust(path, false); err != nil {
		return err
	}
	return adminMac(nil, "/bin/rm", "--", ca)
}
func macTrustAt(path, ca string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	block, rest := pem.Decode(data)
	if block == nil || block.Type != "CERTIFICATE" || len(bytes.TrimSpace(rest)) != 0 {
		return fmt.Errorf("invalid CA at %s", path)
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return err
	}
	if !cert.IsCA || cert.CheckSignatureFrom(cert) != nil {
		return fmt.Errorf("expected a self-signed CA at %s", path)
	}

	if _, err := putRootFile(ca, pem.EncodeToMemory(block), nil); err != nil {
		return fmt.Errorf("verify machine CA identity: %w", err)
	}
	// SSL evaluation of the CA alone treats it as an end-entity and can
	// report invalid extended key usage even for a trusted root. Compare the
	// admin SSL trust entry and exact keychain certificate. Real server
	// certificates are verified over the public listener after publication.
	temp, err := os.MkdirTemp("", "jarvis-trust-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(temp)
	expected := filepath.Join(temp, "expected.plist")
	current := filepath.Join(temp, "current.plist")
	if out, err := exec.Command("/usr/bin/security", "add-trusted-cert", "-r", "trustRoot", "-p", "ssl", "-o", expected, ca).CombinedOutput(); err != nil {
		return fmt.Errorf("construct expected macOS TLS trust policy: %w: %s", err, out)
	}
	// Apple's trust-settings schema indexes certificates by their SHA-1 ID.
	field := fmt.Sprintf("trustList.%X.trustSettings", sha1.Sum(cert.Raw))
	policy := func(path string) ([]byte, error) {
		return exec.Command("/usr/bin/plutil", "-extract", field, "xml1", "-o", "-", path).Output()
	}
	want, err := policy(expected)
	if err != nil {
		return fmt.Errorf("read expected macOS TLS trust policy: %w", err)
	}
	const keychain = "/Library/Keychains/System.keychain"
	trusted := func() bool {
		if exec.Command("/usr/bin/security", "trust-settings-export", "-d", current).Run() != nil {
			return false
		}
		got, err := policy(current)
		if err != nil || !bytes.Equal(got, want) {
			return false
		}
		all, err := exec.Command("/usr/bin/security", "find-certificate", "-a", "-c", cert.Subject.CommonName, "-p", keychain).Output()
		if err != nil {
			return false
		}
		for len(all) > 0 {
			b, rest := pem.Decode(all)
			if b == nil {
				break
			}
			if bytes.Equal(b.Bytes, cert.Raw) {
				return true
			}
			all = rest
		}
		return false
	}
	if trusted() {
		return syncBrewTrust(path, true)
	}
	if err := adminMac(nil, "/usr/bin/security", "add-trusted-cert", "-d", "-r", "trustRoot", "-p", "ssl", "-k", keychain, ca); err != nil {
		return err
	}
	if !trusted() {
		return fmt.Errorf("macOS admin TLS trust entry missing for %s", ca)
	}
	fmt.Fprintln(os.Stderr, "Trusted development CA in the system keychain")
	return syncBrewTrust(path, true)
}

func writeMacFile(path string, data []byte) (bool, error) {
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, data) {
		return false, nil
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".jarvis-*")
	if err != nil {
		return false, err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return false, err
	}
	err = os.Rename(tmp.Name(), path)
	return err == nil, err
}
