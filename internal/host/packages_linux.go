package host

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"jarvis/internal/registry"
)

const ppaKey = "B8DC7E53946656EFBCE4C1DD71DAEAAB4AD4CAB6"
const keyring = "/etc/apt/keyrings/jarvis-ondrej-php.asc"

func PHPBinary(version string) string {
	if !registry.Supported(version) {
		return ""
	}
	return "/usr/bin/php" + version
}

func privileged(stdin io.Reader, program string, args ...string) error {
	cmd := exec.Command("/usr/bin/sudo", append([]string{"--", program}, args...)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, os.Stderr, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s %s: %w", program, strings.Join(args, " "), err)
	}
	return nil
}

// All destinations passed here are in root-owned directories. The elevated
// process gets bytes on stdin and never opens a developer-controlled source.
func systemFile(path string, data []byte) (bool, error) {
	old, err := os.ReadFile(path)
	if err == nil && bytes.Equal(old, data) {
		return false, nil
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if err := privileged(bytes.NewReader(data), "/usr/bin/install", "-D", "-m", "0644", "/dev/stdin", path+".jarvis-new"); err != nil {
		return false, err
	}
	if err := privileged(nil, "/usr/bin/mv", "-T", path+".jarvis-new", path); err != nil {
		return false, err
	}
	fmt.Fprintln(os.Stderr, "Updated", path)
	return true, nil
}

func debInstalled(name string) bool {
	out, _ := exec.Command("/usr/bin/dpkg-query", "-W", "-f=${db:Status-Status}", name).Output()
	return string(out) == "installed"
}

func phpPPA() error {
	release, err := os.ReadFile("/etc/os-release")
	if err != nil {
		return err
	}
	fields := map[string]string{}
	for _, line := range strings.Split(string(release), "\n") {
		k, v, ok := strings.Cut(line, "=")
		if ok {
			fields[k] = strings.Trim(v, "\"")
		}
	}
	code := fields["VERSION_CODENAME"]
	if fields["ID"] != "ubuntu" || !regexp.MustCompile(`^[a-z][a-z0-9]+$`).MatchString(code) {
		return fmt.Errorf("PHP provisioning requires an Ubuntu release with a codename")
	}
	if _, err := os.Stat(keyring); errors.Is(err, os.ErrNotExist) {
		client := &http.Client{Timeout: time.Minute}
		resp, err := client.Get("https://keyserver.ubuntu.com/pks/lookup?op=get&search=0x" + ppaKey)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("fetch PHP PPA signing key: %s", resp.Status)
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if err != nil {
			return err
		}
		if !bytes.HasPrefix(data, []byte("-----BEGIN PGP PUBLIC KEY BLOCK-----")) {
			return fmt.Errorf("invalid PHP PPA public key response")
		}
		if _, err := systemFile(keyring, data); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	// APT checks both the keyring and the pinned Launchpad fingerprint.
	source := fmt.Sprintf("Types: deb\nURIs: https://ppa.launchpadcontent.net/ondrej/php/ubuntu\nSuites: %s\nComponents: main\nSigned-By: %s %s\n", code, keyring, ppaKey)
	_, err = systemFile("/etc/apt/sources.list.d/jarvis-ondrej-php.sources", []byte(source))
	return err
}

func EnsurePackages(versions []string) error {
	packages := []string{"nginx", "dnsmasq-base", "systemd-resolved", "ca-certificates", "libnss3-tools", "curl", "unzip", "git", "lsof"}
	for _, version := range versions {
		if !registry.Supported(version) {
			return fmt.Errorf("unsupported PHP branch %q", version)
		}
		for _, suffix := range []string{"cli", "fpm", "common", "xml", "curl", "mbstring", "sqlite3", "zip", "intl", "bcmath"} {
			packages = append(packages, "php"+version+"-"+suffix)
		}
	}
	if err := phpPPA(); err != nil {
		return err
	}
	var missing []string
	for _, p := range packages {
		if !debInstalled(p) {
			missing = append(missing, p)
		}
	}
	// A removed executable may still belong to an installed package.
	var repair []string
	binaries := map[string]string{"/usr/bin/lsof": "lsof", "/usr/sbin/nginx": "nginx", "/usr/sbin/dnsmasq": "dnsmasq-base", "/usr/bin/certutil": "libnss3-tools", "/usr/bin/curl": "curl", "/usr/bin/unzip": "unzip", "/usr/bin/git": "git"}
	for _, v := range versions {
		binaries[PHPBinary(v)] = "php" + v + "-cli"
		binaries["/usr/sbin/php-fpm"+v] = "php" + v + "-fpm"
	}
	for path, pkg := range binaries {
		if info, err := os.Stat(path); (err != nil || info.Mode().Perm()&0111 == 0) && debInstalled(pkg) {
			repair = append(repair, pkg)
		}
	}
	if len(missing)+len(repair) == 0 {
		return nil
	}
	// On a fresh machine prevent nginx-common's postinst from opening a
	// wildcard listener. Existing services and their unit files are untouched.
	if !debInstalled("nginx-common") && !debInstalled("nginx") {
		unit, _ := exec.Command("/usr/bin/systemctl", "show", "-p", "LoadState", "--value", "nginx.service").Output()
		if strings.TrimSpace(string(unit)) == "not-found" {
			if err := privileged(nil, "/usr/bin/systemctl", "mask", "nginx.service"); err != nil {
				return err
			}
		}
	}
	return installDebs(missing, repair)
}

func EnsureNodePackages() error {
	// Official Node LTS binaries use libatomic on Ubuntu ARM64.
	if debInstalled("libatomic1") {
		return nil
	}
	return installDebs([]string{"libatomic1"}, nil)
}

func installDebs(missing, repair []string) error {
	apt := func(args ...string) error {
		return privileged(os.Stdin, "/usr/bin/env", append([]string{"DEBIAN_FRONTEND=noninteractive", "/usr/bin/apt-get", "-o", "DPkg::Lock::Timeout=180"}, args...)...)
	}
	if err := apt("-o", "APT::Update::Error-Mode=any", "update"); err != nil {
		return err
	}
	args := []string{"install", "-y", "--no-install-recommends"}
	if len(repair) > 0 {
		args = append(args, "--reinstall")
	}
	return apt(append(append(args, missing...), repair...)...)
}

func socketPath(v string) string { return filepath.Join("/run/php", "jarvis-"+v+".sock") }
