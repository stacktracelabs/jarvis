package main

import (
	"bytes"
	"crypto/sha256"
	"debug/buildinfo"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"jarvis/internal/host"
	"jarvis/internal/pki"
	"jarvis/internal/registry"
	"jarvis/internal/toolchain"
)

func (p paths) installCLI() error {
	lock, err := p.store.Lock()
	if err != nil {
		return err
	}
	defer lock.Close()
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	target := filepath.Join(p.bin, "jarvis")
	if err := installExecutable(exe, target); err != nil {
		return err
	}
	if err := toolchain.EnsureCLIPath(p.data, p.bin); err != nil {
		return err
	}
	fmt.Println("Open a new terminal and run jarvis install to set up your Laravel environment.")
	return nil
}

func (p paths) reconcile(action string, s registry.State) error {
	if action == "install" {
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		if err := ensureEntrypoints(exe, p.bin); err != nil {
			return err
		}
	}
	if action == "install" || action == "php install" {
		if err := host.EnsurePackages(s.Versions); err != nil {
			return fmt.Errorf("install native packages: %w", err)
		}
	}
	if err := os.MkdirAll(p.data, 0700); err != nil {
		return err
	}
	if action == "install" {
		php := host.PHPBinary(s.Default)
		if !filepath.IsAbs(php) {
			return fmt.Errorf("missing absolute path for PHP %s: %q", s.Default, php)
		}
		if err := toolchain.Ensure(p.data, p.bin, php); err != nil {
			return fmt.Errorf("prepare Composer and Node: %w", err)
		}
	}
	ca, err := pki.EnsureAuthority(p.data)
	if err != nil {
		return err
	}
	cfg := host.Config{CACert: ca, Versions: s.Versions}
	for i, site := range s.Sites {
		// A stored canonical path can itself become a symlink after registration.
		current, err := registry.Directory(site.Root)
		if err != nil {
			return fmt.Errorf("document root for %s.test: %w", site.Name, err)
		}
		if current != site.Root {
			return fmt.Errorf("document root for %s.test moved from %q to %q; unlink and link it again to accept the change", site.Name, site.Root, current)
		}
		name := site.Name + ".test"
		cert, key, err := pki.EnsureSite(p.data, name)
		if err != nil {
			return fmt.Errorf("certificate for %s: %w", name, err)
		}
		cfg.Sites = append(cfg.Sites, host.Site{Name: name, Root: site.Root, PHP: s.Version(i), CertFile: cert, KeyFile: key})
	}
	return host.Configure(cfg)
}

func ensureEntrypoints(source, bin string) error {
	target := filepath.Join(bin, "jarvis")
	var missing []string
	for _, name := range []string{"php", "composer"} {
		path := filepath.Join(bin, name)
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			missing = append(missing, path)
			continue
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			dest, err := os.Readlink(path)
			if err != nil {
				return err
			}
			if dest == "jarvis" || dest == target {
				continue
			}
		}
		return fmt.Errorf("%q already exists and is not a Jarvis entrypoint; move it before installing", path)
	}
	if err := installExecutable(source, target); err != nil {
		return err
	}
	for _, path := range missing {
		if err := os.Symlink("jarvis", path); err != nil {
			return err
		}
		fmt.Fprintln(os.Stderr, "Installed", path)
	}
	dir, err := os.Open(bin)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

func digest(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return nil, err
	}
	return h.Sum(nil), nil
}

func installExecutable(source, target string) error {
	if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
		return err
	}
	src, err := os.Open(source)
	if err != nil {
		return err
	}
	defer src.Close()
	srcInfo, err := src.Stat()
	if err != nil {
		return err
	}
	if !srcInfo.Mode().IsRegular() {
		return fmt.Errorf("Jarvis executable %q is not a regular file", source)
	}
	info, err := os.Lstat(target)
	newFile := errors.Is(err, os.ErrNotExist)
	if !newFile {
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("expected a regular Jarvis executable at %q; move the existing entry before installing", target)
		}
		same := os.SameFile(srcInfo, info)
		if !same && srcInfo.Size() == info.Size() {
			a, err := digest(source)
			if err != nil {
				return err
			}
			b, err := digest(target)
			if err != nil {
				return err
			}
			same = bytes.Equal(a, b)
		}
		if same {
			if info.Mode().Perm()&0100 == 0 {
				return os.Chmod(target, info.Mode().Perm()|0100)
			}
			return nil
		}
		bi, err := buildinfo.ReadFile(target)
		if err != nil || bi.Path != "jarvis/cmd/jarvis" {
			return fmt.Errorf("unrecognized executable at %q; move it before installing Jarvis", target)
		}
	}
	tmp, err := os.CreateTemp(filepath.Dir(target), ".jarvis-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = io.Copy(tmp, src)
	if err == nil {
		err = tmp.Chmod(0755)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if newFile {
		// Link publishes the completed file only if target still doesn't exist.
		err = os.Link(tmp.Name(), target)
	} else {
		err = os.Rename(tmp.Name(), target)
	}
	if err == nil {
		fmt.Fprintln(os.Stderr, "Installed", target)
	}
	return err
}
