package registry

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLinkKeepsNamesAndContainsRoots(t *testing.T) {
	base, err := Directory(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(base, "My Feature")
	public := filepath.Join(project, "public")
	if err := os.MkdirAll(public, 0755); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"artisan", "public/index.php"} {
		if err := os.WriteFile(filepath.Join(project, file), nil, 0644); err != nil {
			t.Fatal(err)
		}
	}
	s := Initial()
	name, err := s.Link(project, "", "")
	if err != nil || name != "my-feature" {
		t.Fatalf("derived name %q: %v", name, err)
	}
	alias := filepath.Join(base, "alias")
	if err := os.Symlink(project, alias); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Link(alias, "", ""); err != nil {
		t.Fatal(err)
	}
	if len(s.Sites) != 1 || s.Sites[0].Project != project || s.Sites[0].Root != public {
		t.Fatal(s.Sites)
	}
	for _, bad := range []struct{ dir, name, root string }{
		{project, "second", "public"}, {project, "", "."}, {base, name, "."},
		{base, "web", ""}, {project, "../broken", "."},
	} {
		if _, err := s.Link(bad.dir, bad.name, bad.root); err == nil {
			t.Errorf("accepted %#v", bad)
		}
	}
	custom := filepath.Join(base, "second")
	if err := os.Mkdir(custom, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(public, filepath.Join(custom, "escape")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Link(custom, "second", "escape"); err == nil {
		t.Fatal("accepted root symlink to sibling project")
	}
	if _, err := s.Link(custom, "api", "."); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Link(custom, "", ""); err != nil || got != "api" {
		t.Fatalf("lost explicit registration: %q, %v", got, err)
	}
}

func TestProjectSelectionUsesDirectoryBoundaries(t *testing.T) {
	s := Initial()
	s.Versions = append(s.Versions, "8.4")
	s.Sites = []Site{{Name: "parent", Project: "/src/app", Root: "/src/app/public"}, {Name: "child", Project: "/src/app/work", Root: "/src/app/work/public", Pin: "8.4"}}
	for path, want := range map[string]int{"/src/app": 0, "/src/app/sub": 0, "/src/app/work/sub": 1, "/src/apple": -1, "/": -1} {
		if got := s.At(path); got != want {
			t.Errorf("At(%q) = %d, want %d", path, got, want)
		}
	}
	s.Default = "8.4"
	s.Sites[1].Pin = "8.5"
	if s.Version(0) != "8.4" || s.Version(1) != "8.5" || s.Version(-1) != "8.4" {
		t.Fatal("unexpected PHP inheritance")
	}
}

func TestMalformedRegistryIsRejected(t *testing.T) {
	store := Store{Dir: t.TempDir()}
	for _, data := range []string{"", "{}", `{"schema":999}`, `{"schema":1,"active":{"default_php":"8.4","installed_php":["8.5"]}}`, `{"schema":1,"active":{"default_php":"8.5","installed_php":["8.5"]}} trailing`} {
		if err := os.WriteFile(filepath.Join(store.Dir, "registry.json"), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := store.Load(); err == nil {
			t.Errorf("accepted registry %q", data)
		}
	}
}
