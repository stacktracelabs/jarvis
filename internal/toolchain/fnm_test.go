package toolchain

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestReuseExternalFnm(t *testing.T) {
	for _, location := range []string{"PATH", "local bin"} {
		t.Run(location, func(t *testing.T) {
			data, bin, prefix, store := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
			exe := filepath.Join(prefix, "fnm")
			if location == "local bin" {
				exe = filepath.Join(bin, "fnm")
			}
			t.Setenv("PATH", prefix)
			env, err := json.Marshal(map[string]string{"FNM_DIR": store})
			if err != nil {
				t.Fatal(err)
			}
			// Only discovery and execution are allowed against the external manager.
			program := "#!/bin/sh\n" +
				"if [ \"$*\" = 'env --json' ]; then printf %s " + shellQuote(string(env)) + "; exit; fi\n" +
				"[ \"$1\" = --fnm-dir ] && [ \"$2\" = " + shellQuote(store) + " ] && [ \"$3\" = exec ] || exit 1\n" +
				"shift 5; exec \"$@\"\n"
			if err := os.WriteFile(exe, []byte(program), 0700); err != nil {
				t.Fatal(err)
			}
			const pinned = "v26.1.0"
			if err := os.WriteFile(filepath.Join(data, "node-version"), []byte(pinned), 0600); err != nil {
				t.Fatal(err)
			}
			nodeBin := filepath.Join(store, "node-versions", pinned, "installation", "bin")
			if err := os.MkdirAll(nodeBin, 0700); err != nil {
				t.Fatal(err)
			}
			for name, version := range map[string]string{"node": pinned, "npm": "11.1.0"} {
				if err := os.WriteFile(filepath.Join(nodeBin, name), []byte("#!/bin/sh\necho "+version+"\n"), 0700); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Mkdir(filepath.Join(store, "aliases"), 0700); err != nil {
				t.Fatal(err)
			}
			const previous = "../node-versions/v22.0.0/installation"
			alias := filepath.Join(store, "aliases", "default")
			if err := os.Symlink(previous, alias); err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 2; i++ {
				got, err := EnsureNode(data, bin)
				if err != nil || !got.external || got.Executable != exe || got.Dir != store {
					t.Fatalf("external fnm: %#v, %v", got, err)
				}
				t.Setenv("PATH", t.TempDir()) // Repairs can run outside the login shell.
			}
			if got, err := os.Readlink(alias); err != nil || got != previous {
				t.Fatalf("changed default: %q, %v", got, err)
			}
			for _, name := range []string{"fnm-bin", "fnm-shim", "fnm"} {
				if _, err := os.Lstat(filepath.Join(data, name)); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("unexpected managed %s: %v", name, err)
				}
			}
		})
	}
}
