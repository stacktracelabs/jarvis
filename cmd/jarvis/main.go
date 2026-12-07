package main

import (
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"text/tabwriter"

	"jarvis/internal/host"
	"jarvis/internal/registry"
	"jarvis/internal/remote"
)

var version = "dev"

const usage = `Jarvis — a local Laravel development environment for macOS and Ubuntu

  jarvis install [--with node]        Install or repair the stack and selected components
  jarvis install --cli-only           Install the jarvis command for your account
  jarvis add node                     Add Node.js LTS, npm, and fnm to this environment
  jarvis link [name] [--root path]    Serve this project at https://<name>.test
  jarvis sites                        List active URLs, PHP versions and directories
  jarvis unlink [name]                Stop serving this project or a named site
  jarvis php [args...]                Run PHP using the current project's PHP version
  jarvis composer [args...]           Run Composer using the current project's PHP version
  jarvis php install 8.4|8.5          Install a PHP branch alongside existing branches
  jarvis php default 8.4|8.5          Select the default installed PHP branch
  jarvis php use 8.4|8.5              Select an installed PHP version for this project
  jarvis remote enable [ip[:port]]    Enable private access and show a pairing code
  jarvis remote disable               Close incoming connections
  jarvis connect <ip>:<port>          Pair with another Jarvis environment
  jarvis disconnect <ip>:<port>       Remove a saved connection and its local routes
  jarvis version                      Show the Jarvis version
  jarvis help                         Show this help

Outside a linked project, PHP and Composer use the default PHP version.
Open a new shell after install to pick up the managed entrypoints.
`

type paths struct {
	store registry.Store
	data  string
	bin   string
}

func pathsFor(home string) paths {
	return paths{registry.Store{Dir: filepath.Join(home, ".config/jarvis")}, filepath.Join(home, ".local/share/jarvis"), filepath.Join(home, ".local/bin")}
}

func main() {
	if err := run(filepath.Base(os.Args[0]), os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "jarvis:", err)
		os.Exit(1)
	}
}

func run(entry string, args []string) error {
	shim := entry == "php" || entry == "composer"
	if !shim && (len(args) == 0 || (len(args) == 1 && (args[0] == "help" || args[0] == "--help" || args[0] == "-h"))) {
		fmt.Print(usage)
		return nil
	}
	if !shim && len(args) == 1 && args[0] == "version" {
		_, err := fmt.Println("jarvis", version)
		return err
	}
	if !shim && args[0] == "remote-agent" && len(args) == 2 && filepath.IsAbs(args[1]) {
		return pathsFor(args[1]).remoteCommand(args[1], args)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	if !filepath.IsAbs(home) {
		return fmt.Errorf("developer account needs an absolute home directory")
	}
	p := pathsFor(home)
	if shim {
		return p.runProjectTool(entry, args)
	}
	if args[0] == "sites" && len(args) == 1 {
		r, err := p.store.Load()
		if err != nil {
			return err
		}
		if r.Pending != nil {
			fmt.Fprintf(os.Stderr, "Pending %q operation. Run jarvis install to finish it.\n", r.Pending.Request.Action)
		}
		return p.listEnvironments(os.Stdout, r.Active)
	}
	if args[0] == "remote" || args[0] == "connect" || args[0] == "disconnect" {
		return p.remoteCommand(home, args)
	}
	req, err := parse(args)
	if err != nil {
		return err
	}
	if req.Action == "php" || req.Action == "composer" {
		return p.runProjectTool(req.Action, args[1:])
	}
	if os.Geteuid() == 0 {
		return errors.New("run jarvis as your developer account; it requests sudo for individual system steps")
	}
	if req.Action == "install --cli-only" {
		return p.installCLI()
	}
	// A running agent reads the same registry. Upgrade it before a command
	// first publishes a format that the older service cannot read.
	if req.Action != "install" {
		if err := p.prepareRegistryUpgrade(home); err != nil {
			return err
		}
	}
	if req.Action == "link" || req.Action == "php use" || (req.Action == "unlink" && req.Name == "") {
		req.Project, err = registry.Directory(".")
		if err != nil {
			return err
		}
	}
	result, err := change(p.store, req, p.reconcile, firstInstallComponent)
	if err == nil {
		if req.Action == "install" {
			if _, statErr := os.Stat(filepath.Join(p.data, "remote")); statErr == nil {
				state, e := remote.Load(p.store)
				if e != nil {
					return e
				}
				ip := ""
				if state.Listen != "" {
					ap, e := netip.ParseAddrPort(state.Listen)
					if e != nil {
						return e
					}
					ip = ap.Addr().String()
				}
				if e = host.DirectPorts(p.data, ip); e != nil {
					return e
				}
				if err = p.startAgent(home); err != nil {
					return err
				}
				if _, err = remote.Call(p.data, remote.Command{Action: "reload"}); err != nil {
					return err
				}
			}
		}
		fmt.Println(result)
	}
	return err
}

func (p paths) runProjectTool(tool string, args []string) error {
	r, err := p.store.Load()
	if err != nil {
		return err
	}
	if r.Active == nil {
		return errors.New("run jarvis install to finish setting up the developer account")
	}
	dir, err := registry.Directory(".")
	if err != nil {
		return err
	}
	site := r.Active.At(dir)
	php := host.PHPBinary(r.Active.Version(site))
	argv, err := dispatchArgs(php, p.data, tool, args)
	if err != nil {
		return err
	}
	if tool == "php" && site >= 0 && len(args) >= 2 && filepath.Base(args[0]) == "artisan" && args[1] == "reverb:start" {
		if _, explicit := os.LookupEnv("REVERB_SERVER_HOST"); !explicit {
			os.Setenv("REVERB_SERVER_HOST", "127.0.0.1")
		}
		if err := remote.RecordReverb(p.data, r.Active.Sites[site]); err != nil {
			return err
		}
	}
	if err := syscall.Exec(php, argv, os.Environ()); err != nil {
		return fmt.Errorf("execute %q: %w (run jarvis install to repair PHP)", php, err)
	}
	return nil
}

func dispatchArgs(php, data, entry string, args []string) ([]string, error) {
	if !filepath.IsAbs(php) {
		return nil, fmt.Errorf("missing absolute path for selected PHP interpreter: %q", php)
	}
	argv := []string{php}
	if entry == "composer" {
		argv = append(argv, filepath.Join(data, "composer.phar"))
	}
	return append(argv, args...), nil
}

func parse(args []string) (registry.Request, error) {
	var r registry.Request
	if len(args) == 0 {
		return r, errors.New("expected a command; run jarvis help")
	}
	r.Action = args[0]
	switch r.Action {
	case "install":
		if len(args) == 1 {
			return r, nil
		}
		if len(args) == 2 && args[1] == "--cli-only" {
			r.Action = "install --cli-only"
			return r, nil
		}
		switch {
		case len(args) == 3 && args[1] == "--with":
			r.Component = args[2]
		case len(args) == 2 && strings.HasPrefix(args[1], "--with="):
			r.Component = strings.TrimPrefix(args[1], "--with=")
		default:
			return r, errors.New("usage: jarvis install [--with node] or jarvis install --cli-only")
		}
		return r, registry.CheckComponent(r.Component)
	case "add":
		if len(args) != 2 {
			return r, errors.New("usage: jarvis add node")
		}
		r.Component = args[1]
		return r, registry.CheckComponent(r.Component)
	case "unlink":
		if len(args) == 1 {
			return r, nil
		}
		if len(args) == 2 {
			name, err := registry.Name(args[1])
			r.Name = name
			return r, err
		}
	case "link":
		for i := 1; i < len(args); i++ {
			arg := args[i]
			switch {
			case arg == "--root" || strings.HasPrefix(arg, "--root="):
				if r.Root != "" {
					return r, errors.New("--root may be specified once")
				}
				if arg == "--root" {
					i++
					if i == len(args) {
						return r, errors.New("--root requires a directory")
					}
					r.Root = args[i]
				} else {
					r.Root = strings.TrimPrefix(arg, "--root=")
				}
				if r.Root == "" {
					return r, errors.New("--root requires a directory")
				}
			default:
				if r.Name != "" {
					return r, errors.New("link accepts one site name and an optional --root path")
				}
				name, err := registry.Name(arg)
				if err != nil {
					return r, err
				}
				r.Name = name
			}
		}
		return r, nil
	case "composer":
		return r, nil
	case "php":
		if len(args) < 2 || (args[1] != "install" && args[1] != "default" && args[1] != "use") {
			return r, nil
		}
		if len(args) != 3 {
			return r, fmt.Errorf("usage: jarvis php %s <8.4|8.5>", args[1])
		}
		if !registry.Supported(args[2]) {
			return r, fmt.Errorf("unsupported PHP %q; choose 8.4 or 8.5", args[2])
		}
		r.Action, r.Version = "php "+args[1], args[2]
		return r, nil
	}
	return r, fmt.Errorf("invalid command %q; run jarvis help", strings.Join(args, " "))
}

func listSites(w io.Writer, active *registry.State) error {
	if active == nil || len(active.Sites) == 0 {
		_, err := fmt.Fprintln(w, "No sites registered.")
		return err
	}
	t := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(t, "URL\tPHP\tSELECTION\tPROJECT\tDOCUMENT ROOT")
	for i, site := range active.Sites {
		mode := "default"
		if site.Pin != "" {
			mode = "pinned"
		}
		fmt.Fprintf(t, "https://%s.test\t%s\t%s\t%s\t%s\n", site.Name, active.Version(i), mode, site.Project, site.Root)
	}
	return t.Flush()
}
