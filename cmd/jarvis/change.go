package main

import (
	"fmt"
	"reflect"
	"slices"

	"jarvis/internal/registry"
	"jarvis/internal/remote"
)

type reconcileFunc func(action string, state registry.State) error

func change(store registry.Store, req registry.Request, reconcile reconcileFunc, firstInstallChoice func() (string, error)) (string, error) {
	lock, err := store.Lock()
	if err != nil {
		return "", err
	}
	defer lock.Close()
	r, err := store.Load()
	if err != nil {
		return "", err
	}
	if req.Action == "install" && req.Component == "" && r.Active == nil && r.Pending == nil && firstInstallChoice != nil {
		req.Component, err = firstInstallChoice()
		if err != nil {
			return "", err
		}
	}
	desired := registry.Initial()
	if r.Active != nil {
		desired = r.Active.Clone()
	}
	mode := "routes"
	if req.Action == "php install" || req.Action == "install" {
		mode = req.Action
	} else if req.Action == "add" {
		mode = "components"
	}
	if r.Pending != nil {
		pending := r.Pending
		removeSite := req.Action == "unlink" && r.Active != nil && unlinkIndex(req, pending.Desired) >= 0
		if req.Action != "install" && req != pending.Request && !removeSite {
			return "", fmt.Errorf("an earlier %q operation is unfinished; repeat it or run jarvis install before %q", pending.Request.Action, req.Action)
		}
		desired = pending.Desired.Clone()
		if mode != "install" {
			mode = pending.Reconcile
			if removeSite && mode == "components" {
				mode = "install" // Finish the component and publish the changed web routes.
			}
		}
	} else if r.Active == nil && req.Action != "install" {
		return "", fmt.Errorf("run jarvis install before %s", req.Action)
	}

	// The journal already holds the outcome, even when unlink removed the
	// directory from which the original request was made.
	resume := r.Pending != nil && req == r.Pending.Request
	var result string
	if resume {
		result = completion(req, desired)
	} else {
		result, err = apply(req, &desired)
		if err != nil {
			return "", err
		}
	}
	if req.Action == "link" {
		routes, err := remote.Load(store)
		if err != nil {
			return "", err
		}
		for _, site := range desired.Sites {
			if owner := routes.Owners[site.Name]; owner != "" {
				return "", fmt.Errorf("%s.test is already served by %s; choose another site name", site.Name, owner)
			}
		}
	}
	for i := range desired.Sites {
		desired.Sites[i].LegacyDevPort = 0
	}
	if err := desired.Validate(); err != nil {
		return "", err
	}
	needsCommit := r.Pending != nil || !reflect.DeepEqual(r.Active, &desired)
	if !needsCommit && req.Action == "unlink" {
		return result, nil
	}
	if needsCommit && (!resume || r.Pending.Reconcile != mode) {
		// Keep the original request available for a retry during full repair.
		ticket := req
		if req.Action == "install" && r.Pending != nil {
			ticket = r.Pending.Request
		}
		r.Pending = &registry.Pending{Request: ticket, Desired: desired, Reconcile: mode}
		if err := store.Save(r); err != nil {
			return "", fmt.Errorf("save desired state: %w", err)
		}
	}
	if err := reconcile(mode, desired); err != nil {
		return "", fmt.Errorf("%s: %w (retry the command or run jarvis install)", req.Action, err)
	}
	if needsCommit || r.Schema != registry.CurrentSchema {
		r.Active, r.Pending = &desired, nil
		if err := store.Save(r); err != nil {
			return "", fmt.Errorf("publish active registry after reconciliation: %w", err)
		}
	}
	return result, nil
}

func unlinkIndex(req registry.Request, s registry.State) int {
	if req.Name != "" {
		return s.ByName(req.Name)
	}
	// An exact match keeps a repeated unlink of a nested project from
	// removing its parent after the first command succeeds.
	return slices.IndexFunc(s.Sites, func(site registry.Site) bool { return site.Project == req.Project })
}

func apply(req registry.Request, s *registry.State) (string, error) {
	switch req.Action {
	case "install", "add":
		if req.Component != "" && !slices.Contains(s.Components, req.Component) {
			s.Components = append(s.Components, req.Component)
		}
	case "link":
		name, err := s.Link(req.Project, req.Name, req.Root)
		if err != nil {
			return "", err
		}
		return "https://" + name + ".test", nil
	case "unlink":
		i := unlinkIndex(req, *s)
		if i < 0 {
			if req.Name == "" {
				return "", fmt.Errorf("%q is not a registered project directory; run unlink at the project root or use jarvis unlink <name>", req.Project)
			}
			return "Site is already unlinked.", nil
		}
		s.Sites = slices.Delete(s.Sites, i, i+1)
	case "php install":
		if !slices.Contains(s.Versions, req.Version) {
			s.Versions = append(s.Versions, req.Version)
			slices.Sort(s.Versions)
		}
	case "php default", "php use":
		if !slices.Contains(s.Versions, req.Version) {
			return "", fmt.Errorf("install PHP %s first with jarvis php install %s", req.Version, req.Version)
		}
		if req.Action == "php default" {
			s.Default = req.Version
		} else {
			i := s.At(req.Project)
			if i < 0 {
				return "", fmt.Errorf("%q is outside every linked project. Run jarvis link from the project root first", req.Project)
			}
			s.Sites[i].Pin = req.Version
		}
	default:
		return "", fmt.Errorf("unknown operation %q", req.Action)
	}
	return completion(req, *s), nil
}

func completion(req registry.Request, s registry.State) string {
	switch req.Action {
	case "add":
		return fmt.Sprintf("Component %s is ready. Open a new shell to use it.", req.Component)
	case "link":
		if i := s.At(req.Project); i >= 0 {
			return "https://" + s.Sites[i].Name + ".test"
		}
	case "unlink":
		return "Site unlinked."
	case "php install":
		return "PHP " + req.Version + " is installed."
	case "php default":
		return "Default PHP is " + req.Version + "."
	case "php use":
		return "This project now uses PHP " + req.Version + "."
	}
	return fmt.Sprintf("Jarvis is ready. Default PHP %s, %d registered site(s). Open a new shell to use php and composer.", s.Default, len(s.Sites))
}
