package main

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"jarvis/internal/registry"
)

func succeed(string, registry.State) error { return nil }
func fail(string, registry.State) error    { return errors.New("injected reconciliation failure") }

func mustChange(t *testing.T, s registry.Store, r registry.Request) {
	t.Helper()
	if _, err := change(s, r, succeed, nil); err != nil {
		t.Fatal(err)
	}
}

func TestFailedLinkKeepsActiveUntilRecovery(t *testing.T) {
	s := registry.Store{Dir: t.TempDir()}
	mustChange(t, s, registry.Request{Action: "install"})
	dir, err := registry.Directory(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	req := registry.Request{Action: "link", Project: dir, Name: "shop", Root: "."}
	if _, err := change(s, req, fail, nil); err == nil {
		t.Fatal("injected failure lost")
	}
	r, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Active.Sites) != 0 || r.Pending.Desired.ByName("shop") < 0 {
		t.Fatal(r)
	}
	other := req
	other.Project = t.TempDir()
	if _, err := change(s, other, succeed, nil); err == nil {
		t.Fatal("unrelated link replaced pending registration")
	}
	res, err := change(s, req, func(mode string, _ registry.State) error {
		if mode != "routes" {
			t.Fatalf("link recovery unnecessarily invoked %q", mode)
		}
		return nil
	}, nil)
	if err != nil || res != "https://shop.test" {
		t.Fatal(res, err)
	}
	if _, err := change(s, other, succeed, nil); err == nil || !strings.Contains(err.Error(), dir) {
		t.Fatalf("expected collision naming existing owner, got %v", err)
	}
	if _, err := change(s, registry.Request{Action: "unlink", Name: "shop"}, fail, nil); err == nil {
		t.Fatal("unlink failure lost")
	}
	r, err = s.Load()
	if err != nil || r.Active.ByName("shop") < 0 || r.Pending.Desired.ByName("shop") >= 0 {
		t.Fatal(r, err)
	}
	mustChange(t, s, registry.Request{Action: "install"})
	r, err = s.Load()
	if err != nil || r.Pending != nil || len(r.Active.Sites) != 0 {
		t.Fatal(r, err)
	}
}

func TestUnlinkDuringRecoveryRetainsPendingPackageInstall(t *testing.T) {
	s := registry.Store{Dir: t.TempDir()}
	mustChange(t, s, registry.Request{Action: "install"})
	mustChange(t, s, registry.Request{Action: "link", Project: t.TempDir(), Name: "old", Root: "."})
	if _, err := change(s, registry.Request{Action: "php install", Version: "8.4"}, fail, nil); err == nil {
		t.Fatal("expected failure")
	}
	req := registry.Request{Action: "unlink", Name: "old"}
	if _, err := change(s, req, fail, nil); err == nil {
		t.Fatal("expected failure")
	}
	_, err := change(s, req, func(mode string, state registry.State) error {
		if mode != "php install" || len(state.Sites) != 0 || len(state.Versions) != 2 {
			t.Fatalf("lost pending changes: %q %#v", mode, state)
		}
		return nil
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
}

func TestConcurrentLinksBothSurvive(t *testing.T) {
	s := registry.Store{Dir: t.TempDir()}
	mustChange(t, s, registry.Request{Action: "install"})
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, name := range []string{"one", "two"} {
		req := registry.Request{Action: "link", Project: t.TempDir(), Name: name, Root: "."}
		wg.Add(1)
		go func() { defer wg.Done(); _, err := change(s, req, succeed, nil); errs <- err }()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	r, err := s.Load()
	if err != nil || len(r.Active.Sites) != 2 {
		t.Fatal(r, err)
	}
}

func TestEntrypointsPreserveForeignFilesAndUseOneExecutable(t *testing.T) {
	bin := t.TempDir()
	src := filepath.Join(t.TempDir(), "distribution")
	if err := os.WriteFile(src, []byte("fixture binary"), 0755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"php", "composer", "jarvis"} {
		path := filepath.Join(bin, name)
		if err := os.WriteFile(path, []byte("existing program"), 0755); err != nil {
			t.Fatal(err)
		}
		if err := ensureEntrypoints(src, bin); err == nil {
			t.Fatalf("accepted foreign %s", name)
		}
		got, err := os.ReadFile(path)
		if err != nil || string(got) != "existing program" {
			t.Fatalf("changed foreign file %s: %v", name, err)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 2; i++ {
		if err := ensureEntrypoints(src, bin); err != nil {
			t.Fatal(err)
		}
	}
	info, err := os.Lstat(filepath.Join(bin, "jarvis"))
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0100 == 0 {
		t.Fatal(info, err)
	}
	for _, name := range []string{"php", "composer"} {
		if target, err := os.Readlink(filepath.Join(bin, name)); err != nil || target != "jarvis" {
			t.Fatal(target, err)
		}
	}
}

func TestDispatchPreservesArguments(t *testing.T) {
	php := "/opt/php84/bin/php"
	dir := "/home/dev/.local/share/jarvis"
	input := []string{"script with spaces", "--", "a=b", ""}
	for _, entry := range []string{"php", "composer"} {
		want := []string{php}
		if entry == "composer" {
			want = append(want, filepath.Join(dir, "composer.phar"))
		}
		want = append(want, input...)
		got, err := dispatchArgs(php, dir, entry, input)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: %#v %v", entry, got, err)
		}
	}
	if _, err := dispatchArgs("php", dir, "php", nil); err == nil {
		t.Fatal("accepted recursive PATH dispatch")
	}
}

func TestProjectToolCommandsAndPHPManagement(t *testing.T) {
	for _, tc := range []struct {
		args   []string
		action string
	}{
		{[]string{"php"}, "php"},
		{[]string{"php", "--help"}, "php"},
		{[]string{"php", "artisan", "list"}, "php"},
		{[]string{"php", "./install", "8.4"}, "php"},
		{[]string{"composer"}, "composer"},
		{[]string{"composer", "install", "--no-dev"}, "composer"},
		{[]string{"php", "install", "8.4"}, "php install"},
		{[]string{"php", "default", "8.5"}, "php default"},
		{[]string{"php", "use", "8.4"}, "php use"},
	} {
		req, err := parse(tc.args)
		if err != nil || req.Action != tc.action {
			t.Errorf("%q: got %q, %v; want %q", tc.args, req.Action, err, tc.action)
		}
	}
	for _, args := range [][]string{{"php", "use"}, {"php", "install", "8.3"}} {
		if _, err := parse(args); err == nil {
			t.Errorf("expected an error for %q", args)
		}
	}
}

func TestDefaultAndPinRemainIndependentAcrossNestedProjects(t *testing.T) {
	dir, err := registry.Directory(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	child := filepath.Join(dir, "child")
	if err := os.Mkdir(child, 0755); err != nil {
		t.Fatal(err)
	}
	s := registry.Store{Dir: t.TempDir()}
	for _, req := range []registry.Request{
		{Action: "install"},
		{Action: "link", Project: dir, Name: "parent", Root: "."},
		{Action: "link", Project: child, Name: "child", Root: "."},
		{Action: "php install", Version: "8.4"},
		{Action: "php use", Project: filepath.Join(child, "sub"), Version: "8.5"},
		{Action: "php default", Version: "8.4"},
	} {
		mustChange(t, s, req)
	}
	r, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	if r.Active.Version(r.Active.At(dir)) != "8.4" || r.Active.Version(r.Active.At(child)) != "8.5" {
		t.Fatal(r.Active)
	}
	req := registry.Request{Action: "unlink", Project: child}
	mustChange(t, s, req)
	if _, err := change(s, req, succeed, nil); err == nil {
		t.Fatal("second unlink should diagnose the unregistered directory")
	}
	r, err = s.Load()
	if err != nil || len(r.Active.Sites) != 1 || r.Active.Sites[0].Name != "parent" {
		t.Fatal(r, err)
	}
}
