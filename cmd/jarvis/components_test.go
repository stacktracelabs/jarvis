package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"jarvis/internal/registry"
)

func TestComponentCommands(t *testing.T) {
	for _, args := range [][]string{{"add", "node"}, {"install", "--with", "node"}, {"install", "--with=node"}} {
		r, err := parse(args)
		if err != nil || r.Component != "node" || r.Action != args[0] {
			t.Errorf("%q: %#v %v", args, r, err)
		}
	}
	for _, args := range [][]string{{"add"}, {"add", "postgres"}, {"install", "--with"}, {"install", "--with="}, {"install", "--cli-only", "--with", "node"}} {
		if _, err := parse(args); err == nil {
			t.Errorf("accepted %q", args)
		}
	}
}

func TestComponentChoiceAndRecovery(t *testing.T) {
	for _, first := range []string{"", "node"} {
		t.Run("first="+first, func(t *testing.T) {
			store := registry.Store{Dir: t.TempDir()}
			install := registry.Request{Action: "install"}
			choice := func() (string, error) { return first, nil }
			noPrompt := func() (string, error) { t.Fatal("prompted again"); return "", nil }
			if _, err := change(store, install, fail, choice); err == nil {
				t.Fatal("expected interrupted install")
			}
			check := func(action, component string) reconcileFunc {
				return func(mode string, s registry.State) error {
					var want []string
					if component != "" {
						want = []string{component}
					}
					if mode != action || !slices.Equal(s.Components, want) {
						t.Fatalf("reconciling %q with %v, want %q with %v", mode, s.Components, action, want)
					}
					return nil
				}
			}
			if _, err := change(store, install, check("install", first), noPrompt); err != nil {
				t.Fatal(err)
			}
			add := registry.Request{Action: "add", Component: "node"}
			if _, err := change(store, add, fail, noPrompt); err == nil {
				t.Fatal("expected interrupted add")
			}
			if _, err := change(store, install, check("install", "node"), noPrompt); err != nil {
				t.Fatal(err)
			}
			if _, err := change(store, add, check("components", "node"), noPrompt); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestLegacyInstallRetainsNode(t *testing.T) {
	const old = `{"default_php":"8.5","installed_php":["8.5"]}`
	for _, snapshot := range []string{`"active":` + old, `"pending":{"request":{"action":"install"},"reconcile":"install","desired":` + old + `}`} {
		store := registry.Store{Dir: t.TempDir()}
		data := []byte(`{"schema":1,` + snapshot + `}`)
		if err := os.WriteFile(filepath.Join(store.Dir, "registry.json"), data, 0600); err != nil {
			t.Fatal(err)
		}
		_, err := change(store, registry.Request{Action: "install"}, succeed, func() (string, error) {
			t.Fatal("prompted during migration")
			return "", nil
		})
		if err != nil {
			t.Fatal(err)
		}
		r, err := store.Load()
		if err != nil || r.Schema != registry.CurrentSchema || r.Active == nil || !slices.Equal(r.Active.Components, []string{"node"}) {
			t.Fatal(r, err)
		}
	}
}
