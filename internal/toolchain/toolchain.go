// Package toolchain installs developer-owned CLI tools and shell integration.
package toolchain

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Upstream SHA-256 from getcomposer.org/download/2.11.3/composer.phar.sha256sum
// and the digest field of github.com/Schniz/fnm release v1.39.0.
const composerURL = "https://getcomposer.org/download/2.11.3/composer.phar"
const composerHash = "04f8b003da4e3a2459056591fbfebd02b4dc3e5adeb158616b90cf55a65113ec"
const fnmRelease = "https://github.com/Schniz/fnm/releases/download/v1.39.0/"

type asset struct {
	name, hash string
}

func fnmAsset(platform, arch string) (asset, error) {
	switch {
	case platform == "darwin" && (arch == "amd64" || arch == "arm64"):
		return asset{"fnm-macos.zip", "f046483e85c53b3278efe49a3620c8680f22efa58a8dabfd03eafc6b59b31a25"}, nil
	case platform == "linux" && arch == "arm64":
		return asset{"fnm-arm64.zip", "4eaff58b2c5bf30d0934027572dd0b5bbb60d2a1af309230b53662d4b1d45599"}, nil
	case platform == "linux" && arch == "amd64":
		return asset{"fnm-linux.zip", "7807664f39d39fc518da1c35ba0181e4b3267603c4b1dedeb4b5fc6ae440a224"}, nil
	default:
		return asset{}, fmt.Errorf("no fnm release for %s/%s", platform, arch)
	}
}

var upstream = &http.Client{Timeout: 5 * time.Minute, CheckRedirect: func(req *http.Request, via []*http.Request) error {
	if req.URL.Scheme != "https" || len(via) >= 10 {
		return fmt.Errorf("invalid release redirect to %s", req.URL)
	}
	return nil
}}

func limitedRead(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err == nil && int64(len(data)) > limit {
		return nil, fmt.Errorf("release data exceeds %d bytes", limit)
	}
	return data, err
}

func fetch(url string, limit int64) ([]byte, error) {
	resp, err := upstream.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: %s", url, resp.Status)
	}
	return limitedRead(resp.Body, limit)
}

func verified(data []byte, hash string) error {
	if fmt.Sprintf("%x", sha256.Sum256(data)) != hash {
		return fmt.Errorf("SHA-256 mismatch (expected %s)", hash)
	}
	return nil
}

// Replace in the destination directory so a failed update leaves its previous
// contents intact. Avoid changing healthy files and shell profile mtimes.
func write(path string, data []byte, mode os.FileMode) error {
	info, err := os.Lstat(path)
	if err == nil {
		if !info.Mode().IsRegular() {
			return fmt.Errorf("expected a regular file at %s", path)
		}
		old, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if bytes.Equal(old, data) {
			if info.Mode().Perm() != mode.Perm() {
				return os.Chmod(path, mode)
			}
			return nil
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".jarvis-install-*")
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
	return os.Rename(f.Name(), path)
}

func cached(path, url, hash string, limit int64) ([]byte, error) {
	info, err := os.Lstat(path)
	if err == nil {
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("invalid cached release %s", path)
		}
		if info.Size() <= limit {
			data, err := os.ReadFile(path)
			if err != nil {
				return nil, err
			}
			if verified(data, hash) == nil {
				return data, nil
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	fmt.Fprintln(os.Stderr, "Downloading", url)
	data, err := fetch(url, limit)
	if err != nil {
		return nil, err
	}
	if err := verified(data, hash); err != nil {
		return nil, fmt.Errorf("%s: %w", url, err)
	}
	if err := write(path, data, 0600); err != nil {
		return nil, err
	}
	return data, nil
}

func run(dir, exe string, env []string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("%s %s: %w: %s", filepath.Base(exe), strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(string(out)), nil
}

func installFnm(dataDir, binDir string) (string, error) {
	a, err := fnmAsset(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return "", err
	}
	archive, err := cached(filepath.Join(dataDir, a.name), fnmRelease+a.name, a.hash, 32<<20)
	if err != nil {
		return "", err
	}
	z, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		return "", err
	}
	fnm := filepath.Join(dataDir, "fnm-bin")
	member, err := z.Open("fnm")
	if err != nil {
		return "", fmt.Errorf("%s has no fnm executable: %w", a.name, err)
	}
	defer member.Close()
	binary, err := limitedRead(member, 64<<20)
	if err != nil {
		return "", err
	}
	if err := write(fnm, binary, 0700); err != nil {
		return "", err
	}
	wrapper := "#!/bin/sh\n# Managed by Jarvis\nexec " + shellQuote(fnm) + " --fnm-dir " + shellQuote(filepath.Join(dataDir, "fnm")) + " \"$@\"\n"
	shim := filepath.Join(dataDir, "fnm-shim")
	if err := write(shim, []byte(wrapper), 0700); err != nil {
		return "", err
	}
	path := filepath.Join(binDir, "fnm")
	if dest, err := os.Readlink(path); err == nil && dest == shim {
		return fnm, nil
	}
	if err := os.Symlink(shim, path); err != nil {
		if errors.Is(err, os.ErrExist) {
			return "", fmt.Errorf("%s already contains an unmanaged fnm; move it before installing the Jarvis launcher", path)
		}
		return "", err
	}
	fmt.Fprintln(os.Stderr, "Installed", path)
	return fnm, nil
}

// Ensure is called under the install/registry lock and always runs as the
// developer, including downloads, fnm commands, and profile updates.
func Ensure(dataDir, binDir, phpBin string) error {
	for _, path := range []string{dataDir, binDir, phpBin} {
		if !filepath.IsAbs(path) {
			return fmt.Errorf("expected an absolute toolchain path, got %q", path)
		}
	}
	for _, dir := range []string{dataDir, binDir} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return err
		}
	}
	phar := filepath.Join(dataDir, "composer.phar")
	if _, err := cached(phar, composerURL, composerHash, 8<<20); err != nil {
		return fmt.Errorf("Composer: %w", err)
	}
	out, err := run(dataDir, phpBin, nil, phar, "--no-ansi", "--no-plugins", "--version")
	if err != nil {
		return err
	}
	if !strings.HasPrefix(out, "Composer version 2.") {
		return fmt.Errorf("unexpected Composer version: %s", out)
	}
	fnm, err := installFnm(dataDir, binDir)
	if err != nil {
		return fmt.Errorf("fnm: %w", err)
	}
	if err := ensureNode(dataDir, fnm); err != nil {
		return fmt.Errorf("Node: %w", err)
	}
	return ensureProfiles(dataDir, binDir, phpBin)
}
