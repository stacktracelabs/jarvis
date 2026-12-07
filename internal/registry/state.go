// Package registry stores per-developer projects and their desired PHP versions.
package registry

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

type Site struct {
	Name          string `json:"name"` // A single DNS label.
	Project       string `json:"project"`
	Root          string `json:"root"`
	LegacyDevPort int    `json:"dev_port,omitempty"` // Read older development registries.
	Pin           string `json:"php,omitempty"`      // Empty sites inherit the default.
}

type State struct {
	Default    string   `json:"default_php"`
	Versions   []string `json:"installed_php"`
	Sites      []Site   `json:"sites"`
	Components []string `json:"components"`
}

func Initial() State { return State{Default: "8.5", Versions: []string{"8.5"}, Components: []string{}} }

func (s State) Clone() State {
	s.Sites = slices.Clone(s.Sites)
	s.Versions = slices.Clone(s.Versions)
	s.Components = slices.Clone(s.Components)
	return s
}

var label = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
var separators = regexp.MustCompile(`[^a-z0-9-]+`)

func Name(arg string) (string, error) {
	name := strings.TrimSuffix(strings.ToLower(arg), ".test")
	if !label.MatchString(name) {
		return "", fmt.Errorf("invalid site name %q: use 1–63 letters, digits or hyphens, starting and ending with a letter or digit", arg)
	}
	return name, nil
}

func validPath(path string) bool {
	return filepath.IsAbs(path) && filepath.Clean(path) == path && strings.IndexFunc(path, unicode.IsControl) < 0
}

func Directory(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	canonical, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(canonical)
	if err != nil {
		return "", err
	}
	if !info.IsDir() || !validPath(canonical) {
		return "", fmt.Errorf("invalid directory %q", canonical)
	}
	return canonical, nil
}

func contains(parent, path string) bool {
	rel, err := filepath.Rel(parent, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func Supported(version string) bool { return version == "8.4" || version == "8.5" }

func CheckComponent(name string) error {
	if name != "node" {
		return fmt.Errorf("unknown component %q; available: node", name)
	}
	return nil
}

func (s State) Validate() error {
	for i, name := range s.Components {
		if err := CheckComponent(name); err != nil {
			return err
		}
		if slices.Contains(s.Components[:i], name) {
			return fmt.Errorf("duplicate component %q", name)
		}
	}
	if !slices.Contains(s.Versions, s.Default) {
		return fmt.Errorf("default PHP %q is not installed", s.Default)
	}
	seen := map[string]bool{}
	for _, v := range s.Versions {
		if !Supported(v) || seen[v] {
			return fmt.Errorf("invalid or duplicate PHP branch %q", v)
		}
		seen[v] = true
	}
	names, projects := map[string]bool{}, map[string]bool{}
	for _, site := range s.Sites {
		if !label.MatchString(site.Name) || names[site.Name] {
			return fmt.Errorf("invalid or duplicate site name %q", site.Name)
		}
		if !validPath(site.Project) || site.Project == "/" || projects[site.Project] ||
			!validPath(site.Root) || strings.Contains(site.Root, "$") || !contains(site.Project, site.Root) {
			return fmt.Errorf("invalid project or document root for %s.test", site.Name)
		}
		if site.Pin != "" && !seen[site.Pin] {
			return fmt.Errorf("site %s.test needs uninstalled PHP %q", site.Name, site.Pin)
		}
		names[site.Name], projects[site.Project] = true, true
	}
	return nil
}

func (s State) ByName(name string) int {
	return slices.IndexFunc(s.Sites, func(site Site) bool { return site.Name == name })
}

// At returns the innermost registration containing a canonical working directory.
func (s State) At(dir string) int {
	best := -1
	for i, site := range s.Sites {
		if contains(site.Project, dir) && (best < 0 || len(site.Project) > len(s.Sites[best].Project)) {
			best = i
		}
	}
	return best
}

func (s State) Version(i int) string {
	if i >= 0 && s.Sites[i].Pin != "" {
		return s.Sites[i].Pin
	}
	return s.Default
}

func regular(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

// Link preserves an existing registration when invoked again without arguments.
func (s *State) Link(project, name, root string) (string, error) {
	dir, err := Directory(project)
	if err != nil {
		return "", err
	}
	if dir == "/" {
		return "", fmt.Errorf("choose a project directory below /")
	}
	i := slices.IndexFunc(s.Sites, func(site Site) bool { return site.Project == dir })
	if name == "" {
		if i >= 0 {
			name = s.Sites[i].Name
		} else {
			name = strings.Trim(separators.ReplaceAllString(strings.ToLower(filepath.Base(dir)), "-"), "-")
		}
	}
	name, err = Name(name)
	if err != nil {
		return "", err
	}
	if holder := s.ByName(name); holder >= 0 && holder != i {
		return "", fmt.Errorf("https://%s.test already belongs to %q; choose another site name for %q", name, s.Sites[holder].Project, dir)
	}
	if i >= 0 && name != s.Sites[i].Name {
		return "", fmt.Errorf("%q is already linked as https://%s.test; unlink it first to change its name", dir, s.Sites[i].Name)
	}
	if root == "" {
		switch {
		case i >= 0:
			root = s.Sites[i].Root
		case regular(filepath.Join(dir, "artisan")) && regular(filepath.Join(dir, "public", "index.php")):
			root = "public"
		default:
			return "", fmt.Errorf("Laravel was not detected in %q; pass --root with the document directory", dir)
		}
	}
	if !filepath.IsAbs(root) {
		root = filepath.Join(dir, root)
	}
	root, err = Directory(root)
	if err != nil {
		return "", fmt.Errorf("document root: %w", err)
	}
	if !contains(dir, root) {
		return "", fmt.Errorf("document root %q is outside project %q", root, dir)
	}
	if strings.Contains(root, "$") {
		return "", fmt.Errorf("nginx document root %q cannot contain a dollar sign", root)
	}
	if i >= 0 {
		if root != s.Sites[i].Root {
			return "", fmt.Errorf("https://%s.test already serves %q; unlink it first to change its root", name, s.Sites[i].Root)
		}
	} else {
		s.Sites = append(s.Sites, Site{Name: name, Project: dir, Root: root})
		slices.SortFunc(s.Sites, func(a, b Site) int { return strings.Compare(a.Name, b.Name) })
	}
	return name, nil
}
