// Package remote connects Jarvis environments and publishes their linked sites.
package remote

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"jarvis/internal/registry"
)

type Catalog map[string]string // site label to PHP branch

type Peer struct {
	Authority string  `json:"authority,omitempty"`
	Trusted   bool    `json:"trusted,omitempty"`
	Pin       string  `json:"pin"`
	Sites     Catalog `json:"sites"`
}

type State struct {
	Listen  string            `json:"listen,omitempty"`
	Clients map[string]bool   `json:"clients"`
	Peers   map[string]Peer   `json:"peers"`  // canonical IP:port
	Owners  map[string]string `json:"owners"` // remote routes only
}

func Load(store registry.Store) (State, error) {
	s := State{Clients: map[string]bool{}, Peers: map[string]Peer{}, Owners: map[string]string{}}
	b, err := os.ReadFile(filepath.Join(store.Dir, "remote.json"))
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	if err = json.Unmarshal(b, &s); err != nil {
		return s, err
	}
	if s.Clients == nil || s.Peers == nil || s.Owners == nil {
		return s, errors.New("invalid remote registry")
	}
	return s, nil
}

func writeFile(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".remote-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

func (s State) save(store registry.Store) error {
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return writeFile(filepath.Join(store.Dir, "remote.json"), b)
}

func registeredSites(store registry.Store, reservePending bool) (Catalog, error) {
	rec, err := store.Load()
	if err != nil {
		return nil, err
	}
	out := Catalog{}
	if rec.Active != nil {
		for i, site := range rec.Active.Sites {
			out[site.Name] = rec.Active.Version(i)
		}
	}
	// An interrupted local link already holds its name until Jarvis completes
	// the journal. Only active sites are ever advertised to other machines.
	if reservePending && rec.Pending != nil {
		for i, site := range rec.Pending.Desired.Sites {
			out[site.Name] = rec.Pending.Desired.Version(i)
		}
	}
	return out, nil
}

func (c Catalog) validate() error {
	if c == nil {
		return errors.New("missing site catalog")
	}
	for n, v := range c {
		label, err := registry.Name(n)
		if err != nil || n != label || !registry.Supported(v) {
			return fmt.Errorf("invalid advertised site %q", n)
		}
	}
	return nil
}

// Retain each established owner, including a disconnected peer's cached sites.
func (s *State) resolve(local Catalog) {
	for n, owner := range s.Owners {
		if local[n] != "" || !s.Peers[owner].Trusted || s.Peers[owner].Sites[n] == "" {
			delete(s.Owners, n)
		}
	}
	for _, endpoint := range SortedKeys(s.Peers) {
		if !s.Peers[endpoint].Trusted {
			continue
		}
		for n := range s.Peers[endpoint].Sites {
			if local[n] == "" && s.Owners[n] == "" {
				s.Owners[n] = endpoint
			}
		}
	}
}

func SortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
