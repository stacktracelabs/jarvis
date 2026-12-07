package host

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"

	"jarvis/internal/registry"
)

func brewPrefix() string {
	if runtime.GOARCH == "arm64" {
		return "/opt/homebrew"
	}
	return "/usr/local"
}

func PHPBinary(version string) string {
	if !registry.Supported(version) {
		return ""
	}
	return filepath.Join(brewPrefix(), "opt", "php@"+version, "bin/php")
}

func developer() (*user.User, error) {
	u, err := user.Current()
	if err != nil {
		return nil, err
	}
	if os.Geteuid() == 0 || u.Uid == "0" {
		return nil, fmt.Errorf("run Jarvis as the developer account; it requests sudo for system changes")
	}
	return u, nil
}

func runMac(cmd *exec.Cmd) error {
	cmd.Dir = "/"
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s: %w", cmd.Path, err)
	}
	return nil
}

func adminMac(in io.Reader, program string, args ...string) error {
	cmd := exec.Command("/usr/bin/sudo", append([]string{"--", program}, args...)...)
	cmd.Stdin = in
	return runMac(cmd)
}

func brewCommand(u *user.User, program string, args ...string) *exec.Cmd {
	cmd := exec.Command(program, args...)
	cmd.Env = []string{"HOME=" + u.HomeDir, "USER=" + u.Username, "LOGNAME=" + u.Username,
		"PATH=" + brewPrefix() + "/bin:/usr/bin:/bin:/usr/sbin:/sbin", "LC_ALL=C",
		"HOMEBREW_NO_ANALYTICS=1", "HOMEBREW_NO_INSTALL_CLEANUP=1"}
	cmd.Dir = "/"
	return cmd
}

// The upstream installer discovers and installs Apple's Command Line Tools.
// Pin its bytes before executing it with the developer's admin authorization.
func installBrew(u *user.User) error {
	const url = "https://raw.githubusercontent.com/Homebrew/install/1ab2a262b99a9ad41ad610719358647902ede66a/install.sh"
	const checksum = "1a3e980f037257256f665a6dd3a67091d6f760e62459ea73c1bbd2e454c6530b"
	download := exec.Command("/usr/bin/curl", "-q", "--fail", "--silent", "--show-error", "--location", "--proto", "=https", "--proto-redir", "=https", "--retry", "3", "--max-time", "180", url)
	download.Stderr = os.Stderr
	script, err := download.Output()
	if err != nil {
		return fmt.Errorf("download Homebrew installer: %w", err)
	}
	if fmt.Sprintf("%x", sha256.Sum256(script)) != checksum {
		return fmt.Errorf("Homebrew installer checksum mismatch")
	}
	if err := runMac(exec.Command("/usr/bin/sudo", "-v")); err != nil {
		return err
	}
	cmd := brewCommand(u, "/bin/bash", "-c", string(script))
	cmd.Env = append(cmd.Env, "NONINTERACTIVE=1")
	cmd.Stdin = os.Stdin
	return runMac(cmd)
}

func EnsurePackages(versions []string) error {
	u, err := developer()
	if err != nil {
		return err
	}
	prefix := brewPrefix()
	brew := filepath.Join(prefix, "bin/brew")
	tools := []struct{ formula, binary string }{{"nginx", "bin/nginx"}, {"dnsmasq", "sbin/dnsmasq"}}
	for _, v := range versions {
		if !registry.Supported(v) {
			return fmt.Errorf("unsupported PHP branch %q", v)
		}
		tools = append(tools, struct{ formula, binary string }{"php@" + v, "sbin/php-fpm"})
	}
	if _, err := os.Stat(brew); errors.Is(err, os.ErrNotExist) {
		// Avoid running the installer (which can change prefix ownership)
		// over an unrelated or damaged Homebrew repository.
		repo := prefix
		if prefix == "/usr/local" {
			repo = filepath.Join(repo, "Homebrew")
		}
		if err := ownMacState(u); err != nil {
			return err
		}
		marker := filepath.Join(macDB, "brew-bootstrap")
		if _, err := os.Stat(marker); errors.Is(err, os.ErrNotExist) {
			entries, err := os.ReadDir(repo)
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			if len(entries) != 0 {
				return fmt.Errorf("existing %s has no usable brew; repair it before installing Jarvis", repo)
			}
			if _, err := putRootFile(marker, []byte(u.Uid+"\n"), nil); err != nil {
				return err
			}
		}
		if err := installBrew(u); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	for _, t := range tools {
		opt := filepath.Join(prefix, "opt", t.formula)
		paths := []string{filepath.Join(opt, t.binary)}
		if strings.HasPrefix(t.formula, "php@") {
			paths = append(paths, filepath.Join(opt, "bin/php"))
		}
		missing := false
		for _, path := range paths {
			info, err := os.Stat(path)
			if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
				missing = true
			}
		}
		if missing {
			action := "install"
			if out, err := brewCommand(u, brew, "list", "--versions", t.formula).Output(); err == nil && len(out) > 0 {
				action = "reinstall"
			}
			fmt.Fprintln(os.Stderr, "Homebrew", action, t.formula)
			if err := runMac(brewCommand(u, brew, action, t.formula)); err != nil {
				return err
			}
		}
	}
	for _, v := range versions {
		const check = `if (PHP_MAJOR_VERSION.".".PHP_MINOR_VERSION !== $argv[1]) exit(1); foreach (["ctype","curl","dom","fileinfo","filter","hash","mbstring","openssl","pcre","pdo","pdo_sqlite","session","tokenizer","xml"] as $e) { if (!extension_loaded($e)) { fwrite(STDERR,"Missing PHP extension: ".$e.PHP_EOL); exit(1); } }`
		if err := runMac(brewCommand(u, PHPBinary(v), "-r", check, v)); err != nil {
			return fmt.Errorf("verify PHP %s: %w", v, err)
		}
	}
	return nil
}

// The standalone Node distribution has no additional Homebrew dependencies.
func EnsureNodePackages() error { return nil }
