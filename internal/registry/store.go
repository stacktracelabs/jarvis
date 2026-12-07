package registry

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

// Request identifies an interrupted command across CLI invocations.
type Request struct {
	Action    string `json:"action"`
	Component string `json:"component,omitempty"`
	Dev       bool   `json:"dev,omitempty"`
	Project   string `json:"project,omitempty"`
	Name      string `json:"name,omitempty"`
	Root      string `json:"root,omitempty"`
	Version   string `json:"version,omitempty"`
}

type Pending struct {
	Request Request `json:"request"`
	Desired State   `json:"desired"`
	// Reconcile keeps unfinished package/toolchain work when a missing
	// project has to be unlinked during recovery.
	Reconcile string `json:"reconcile"`
}

// Active is published only after the platform successfully reconciles Desired.
// Both snapshots live in one atomic file so ordinary shims need no writer lock.
type Record struct {
	Schema  int      `json:"schema"`
	Active  *State   `json:"active,omitempty"`
	Pending *Pending `json:"pending,omitempty"`
}

type Store struct{ Dir string }

const CurrentSchema = 2

func (s Store) Lock() (*os.File, error) {
	if err := os.MkdirAll(s.Dir, 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(s.Dir, "registry.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func (s Store) Load() (Record, error) {
	path := filepath.Join(s.Dir, "registry.json")
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return Record{Schema: CurrentSchema}, nil
	}
	if err != nil {
		return Record{}, err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var r Record
	if err := dec.Decode(&r); err != nil {
		return Record{}, fmt.Errorf("read %s: %w", path, err)
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return Record{}, fmt.Errorf("unexpected trailing data in %s", path)
	}
	// Version 1 installed Node on every full install, including pending ones.
	if r.Schema == 1 {
		if r.Active != nil {
			r.Active.Components = []string{"node"}
		}
		if r.Pending != nil {
			r.Pending.Desired.Components = []string{"node"}
		}
	}
	if err := r.validate(); err != nil {
		return Record{}, fmt.Errorf("invalid %s: %w", path, err)
	}
	return r, nil
}

func (r Record) validate() error {
	if r.Schema != 1 && r.Schema != CurrentSchema {
		return fmt.Errorf("unsupported schema %d", r.Schema)
	}
	if r.Active == nil && r.Pending == nil {
		return fmt.Errorf("missing active and desired state")
	}
	if r.Active != nil {
		if err := r.Active.Validate(); err != nil {
			return err
		}
	}
	if r.Pending != nil {
		if r.Pending.Request.Action == "" {
			return fmt.Errorf("missing pending operation")
		}
		switch r.Pending.Reconcile {
		case "install", "php install", "components", "routes":
		default:
			return fmt.Errorf("invalid pending reconciliation %q", r.Pending.Reconcile)
		}
		return r.Pending.Desired.Validate()
	}
	return nil
}

// Save must be called while holding Lock. Sync before and after the atomic rename.
func (s Store) Save(r Record) error {
	if err := r.validate(); err != nil {
		return err
	}
	r.Schema = CurrentSchema
	f, err := os.CreateTemp(s.Dir, ".registry-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	err = enc.Encode(r)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err := os.Rename(f.Name(), filepath.Join(s.Dir, "registry.json")); err != nil {
		return err
	}
	dir, err := os.Open(s.Dir)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}
