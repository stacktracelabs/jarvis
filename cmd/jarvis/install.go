package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"debug/buildinfo"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"jarvis/internal/host"
	"jarvis/internal/pki"
	"jarvis/internal/registry"
	"jarvis/internal/toolchain"
)

func firstInstallComponent() (string, error) {
	stty := exec.Command("stty", "-g")
	stty.Stdin = os.Stdin
	if stty.Run() != nil {
		return "", nil
	}
	in := bufio.NewReader(os.Stdin)
	for {
		fmt.Fprint(os.Stderr, "Install Node.js LTS with npm and fnm? [y/N] ")
		line, err := in.ReadString('\n')
		if err != nil {
			return "", fmt.Errorf("read component choice: %w", err)
		}
		switch strings.ToLower(strings.TrimSpace(line)) {
		case "y", "yes":
			return "node", nil
		case "", "n", "no":
			return "", nil
		}
		fmt.Fprintln(os.Stderr, "Enter y or n.")
	}
}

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
	php := host.PHPBinary(s.Default)
	if action == "install" {
		if err := toolchain.EnsureComposer(p.data, php); err != nil {
			return fmt.Errorf("prepare Composer: %w", err)
		}
	}
	if action == "install" || action == "components" {
		var fnm toolchain.Fnm
		if slices.Contains(s.Components, "node") {
			if err := host.EnsureNodePackages(); err != nil {
				return fmt.Errorf("install Node prerequisites: %w", err)
			}
			var err error
			fnm, err = toolchain.EnsureNode(p.data, p.bin)
			if err != nil {
				return err
			}
		}
		if err := toolchain.EnsureProfiles(p.data, p.bin, php, fnm); err != nil {
			return err
		}
		if action == "components" {
			return nil
		}
	}
	ca, err := pki.EnsureAuthority(p.data)
	if err != nil {
		return err
	}
	cfg := host.Config{CACert: ca, Versions: s.Versions}
	if _, err := os.Stat(filepath.Join(p.data, "remote")); err == nil {
		cfg.RemoteDir = filepath.Join(p.data, "remote")
		f, err := os.OpenFile(filepath.Join(cfg.RemoteDir, "hosts"), os.O_CREATE|os.O_RDONLY, 0600)
		if err != nil {
			return err
		}
		if err = f.Close(); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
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
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	if err = pki.PublishLaravelCertificates(home, p.data, cfgCertificates(cfg)); err != nil {
		return err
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

func cfgCertificates(c host.Config) map[string]string {
	files := make(map[string]string, len(c.Sites))
	for _, s := range c.Sites {
		files[s.Name] = filepath.Dir(s.CertFile)
	}
	return files
}
