package toolchain

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

const nodeDist = "https://nodejs.org/dist"

var releaseVersion = regexp.MustCompile(`^v([1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

func nodeArch() string {
	if runtime.GOARCH == "amd64" {
		return "x64"
	}
	return runtime.GOARCH
}

func selectLTS(index []byte, platform, arch string) (string, error) {
	var releases []struct {
		Version string
		LTS     json.RawMessage
		Files   []string
	}
	if err := json.Unmarshal(index, &releases); err != nil {
		return "", err
	}
	target := platform + "-" + arch
	if platform == "darwin" {
		target = "osx-" + arch + "-tar"
	}
	var latest string
	var newest [3]int
	for _, r := range releases {
		var codename string
		if json.Unmarshal(r.LTS, &codename) != nil || codename == "" || !slices.Contains(r.Files, target) {
			continue
		}
		parts := releaseVersion.FindStringSubmatch(r.Version)
		if parts == nil {
			continue
		}
		var version [3]int
		for i := range version {
			n, err := strconv.Atoi(parts[i+1])
			if err != nil {
				return "", fmt.Errorf("invalid release version %s", r.Version)
			}
			version[i] = n
		}
		if slices.Compare(version[:], newest[:]) > 0 {
			newest = version
			latest = r.Version
		}
	}
	if latest == "" {
		return "", fmt.Errorf("no Node LTS release for %s", target)
	}
	return latest, nil
}

func selectedNode(dataDir string) (string, error) {
	path := filepath.Join(dataDir, "node-version")
	b, err := os.ReadFile(path)
	if err == nil {
		v := strings.TrimSpace(string(b))
		if !releaseVersion.MatchString(v) {
			return "", fmt.Errorf("invalid saved Node release at %s", path)
		}
		return v, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	// A deleted selection file can be reconstructed from fnm's own default
	// alias, even after a newer LTS branch becomes available.
	base := filepath.Join(dataDir, "fnm")
	alias := filepath.Join(base, "aliases", "default")
	if dest, err := os.Readlink(alias); err == nil {
		if !filepath.IsAbs(dest) {
			dest = filepath.Join(filepath.Dir(alias), dest)
		}
		v := filepath.Base(filepath.Dir(dest))
		if releaseVersion.MatchString(v) && filepath.Clean(dest) == filepath.Join(base, "node-versions", v, "installation") {
			return v, write(path, []byte(v+"\n"), 0600)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	index, err := fetch(nodeDist+"/index.json", 8<<20)
	if err != nil {
		return "", err
	}
	version, err := selectLTS(index, runtime.GOOS, nodeArch())
	if err != nil {
		return "", err
	}
	return version, write(path, []byte(version+"\n"), 0600)
}

func releaseHash(manifest []byte, name string) (string, error) {
	for _, line := range strings.Split(string(manifest), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 || fields[1] != name {
			continue
		}
		if hash, err := hex.DecodeString(fields[0]); err == nil && len(hash) == 32 {
			return strings.ToLower(fields[0]), nil
		}
	}
	return "", fmt.Errorf("no valid SHA-256 for %s in the Node release", name)
}

func checkNode(dir, fnm, base, version string) error {
	bin := filepath.Join(base, "node-versions", version, "installation", "bin")
	for _, name := range []string{"node", "npm"} {
		path := filepath.Join(bin, name)
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
			return fmt.Errorf("%s is not executable", path)
		}
		out, err := run(dir, fnm, nil, "--fnm-dir", base, "exec", "--using", version, path, "--version")
		if err != nil {
			return err
		}
		if (name == "node" && out != version) || (name == "npm" && !releaseVersion.MatchString("v"+out)) {
			return fmt.Errorf("unexpected %s version %q", name, out)
		}
	}
	return nil
}

func ensureNode(dir string, fnm Fnm) error {
	version, err := selectedNode(dir)
	if err != nil {
		return err
	}
	base := fnm.Dir
	if err := checkNode(dir, fnm.Executable, base, version); err != nil {
		if fnm.external {
			path := filepath.Join(base, "node-versions", version)
			if _, statErr := os.Lstat(path); statErr == nil {
				return fmt.Errorf("repair the existing Node installation at %s: %w", path, err)
			} else if !errors.Is(statErr, os.ErrNotExist) {
				return statErr
			}
		}
		if err := installNode(dir, fnm, version); err != nil {
			return err
		}
	}
	want := filepath.Join(base, "node-versions", version, "installation")
	defaultAlias := filepath.Join(base, "aliases", "default")
	if fnm.external {
		// The developer chooses the default in an existing fnm store.
		if _, err := os.Lstat(defaultAlias); !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	alias, err := filepath.EvalSymlinks(defaultAlias)
	if err == nil {
		a, e1 := os.Stat(alias)
		b, e2 := os.Stat(want)
		if e1 == nil && e2 == nil && os.SameFile(a, b) {
			return nil
		}
	}
	_, err = run(dir, fnm.Executable, nil, "--fnm-dir", base, "default", version)
	return err
}

func installNode(dir string, fnm Fnm, version string) error {
	fmt.Fprintln(os.Stderr, "Installing Node", version, "with fnm")
	name := "node-" + version + "-" + runtime.GOOS + "-" + nodeArch() + ".tar.gz"
	manifest, err := fetch(nodeDist+"/"+version+"/SHASUMS256.txt", 2<<20)
	if err != nil {
		return err
	}
	hash, err := releaseHash(manifest, name)
	if err != nil {
		return err
	}
	archive, err := fetch(nodeDist+"/"+version+"/"+name, 160<<20)
	if err != nil {
		return err
	}
	if err := verified(archive, hash); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}

	// fnm accepts a dist mirror URL and has no local-archive option. Offer
	// only the verified official archive on a transient loopback socket.
	// fnm owns extraction, architecture handling and its installation layout.
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	server := &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/"+version+"/"+name {
			http.NotFound(w, r)
			return
		}
		http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(archive))
	})}
	go server.Serve(l)
	defer server.Close()
	env := []string{"NO_PROXY=127.0.0.1", "no_proxy=127.0.0.1", "FNM_COREPACK_ENABLED=false"}
	// Stage on the store's filesystem so publishing also works with a custom FNM_DIR.
	destDir := filepath.Join(fnm.Dir, "node-versions")
	if err := os.MkdirAll(destDir, 0700); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(fnm.Dir, ".node-install-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	_, err = run(dir, fnm.Executable, env, "--fnm-dir", stage, "--arch", nodeArch(), "--node-dist-mirror", "http://"+l.Addr().String(), "install", version, "--progress", "never")
	if err != nil {
		return err
	}
	if err := checkNode(dir, fnm.Executable, stage, version); err != nil {
		return err
	}

	dest := filepath.Join(destDir, version)
	ready := filepath.Join(stage, "node-versions", version)
	if fnm.external {
		return os.Rename(ready, dest)
	}
	prior := filepath.Join(stage, "previous")
	err = os.Rename(dest, prior)
	existing := err == nil
	if !existing && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Rename(ready, dest); err != nil {
		if existing {
			if rollback := os.Rename(prior, dest); rollback != nil {
				return errors.Join(err, rollback)
			}
		}
		return err
	}
	return nil
}
