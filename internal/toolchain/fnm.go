package toolchain

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

type Fnm struct {
	Executable string `json:"executable"`
	Dir        string `json:"directory"`
	external   bool
}

func resolveFnm(dataDir, binDir string) (Fnm, error) {
	record := filepath.Join(dataDir, "external-fnm.json")
	b, err := os.ReadFile(record)
	if err == nil {
		f := Fnm{external: true}
		if err := json.Unmarshal(b, &f); err != nil || !filepath.IsAbs(f.Executable) || !filepath.IsAbs(f.Dir) {
			return Fnm{}, fmt.Errorf("invalid external fnm configuration at %s", record)
		}
		if _, err := exec.LookPath(f.Executable); err != nil {
			return Fnm{}, fmt.Errorf("restore the external fnm installation at %s: %w", f.Executable, err)
		}
		return f, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return Fnm{}, err
	}

	launcher := filepath.Join(binDir, "fnm")
	shim := filepath.Join(dataDir, "fnm-shim")
	dest, err := os.Readlink(launcher)
	owned := dest == shim
	if errors.Is(err, os.ErrNotExist) {
		// Repair a deleted Jarvis launcher even if another fnm is on PATH.
		_, err := os.Stat(shim)
		owned = err == nil
	}
	if !owned {
		path, err := exec.LookPath(launcher)
		if err != nil {
			path, err = exec.LookPath("fnm")
		}
		if err == nil {
			if !filepath.IsAbs(path) {
				return Fnm{}, fmt.Errorf("external fnm needs an absolute path, got %q", path)
			}
			return useExternalFnm(dataDir, path, record)
		}
		if !errors.Is(err, exec.ErrNotFound) {
			return Fnm{}, err
		}
	}
	path, err := installFnm(dataDir, binDir)
	return Fnm{Executable: path, Dir: filepath.Join(dataDir, "fnm")}, err
}

func useExternalFnm(dataDir, exe, record string) (Fnm, error) {
	out, err := run(dataDir, exe, nil, "env", "--json")
	if err != nil {
		return Fnm{}, fmt.Errorf("inspect external fnm at %s: %w", exe, err)
	}
	var env struct {
		Dir string `json:"FNM_DIR"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil || !filepath.IsAbs(env.Dir) {
		return Fnm{}, fmt.Errorf("external fnm at %s did not report its directory", exe)
	}
	f := Fnm{Executable: exe, Dir: env.Dir, external: true}
	b, err := json.Marshal(f)
	if err != nil {
		return Fnm{}, err
	}
	if err := write(record, b, 0600); err != nil {
		return Fnm{}, err
	}
	fmt.Fprintln(os.Stderr, "Using existing fnm at", exe)
	return f, nil
}
