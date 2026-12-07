package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"jarvis/internal/host"
	"jarvis/internal/registry"
	"jarvis/internal/remote"
)

func (p paths) startAgent(home string) error {
	bin := filepath.Join(p.bin, "jarvis")
	sum, err := digest(bin)
	if err != nil {
		return err
	}
	revision := fmt.Sprintf("%x", sum)
	healthy := func() bool {
		r, err := remote.Call(p.data, remote.Command{Action: "status"})
		return err == nil && r.Revision == revision
	}
	if err = host.RemoteService(bin, home, revision, healthy); err != nil {
		return err
	}
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); {
		if healthy() {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return errors.New("Jarvis remote service did not start")
}

func (p paths) prepareRegistryUpgrade(home string) error {
	if _, err := os.Stat(filepath.Join(p.data, "remote", "agent.lock")); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	rec, err := p.store.Load()
	if err != nil || rec.Schema == registry.CurrentSchema {
		return err
	}
	return p.prepareAgent(home, false)
}

func (p paths) prepareAgent(home string, configureRoutes bool) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	sum, err := digest(exe)
	if err != nil {
		return err
	}
	if r, err := remote.Call(p.data, remote.Command{Action: "status"}); err == nil && r.Revision == fmt.Sprintf("%x", sum) {
		return nil
	}
	lock, err := p.store.Lock()
	if err != nil {
		return err
	}
	err = func() error {
		defer lock.Close()
		rec, err := p.store.Load()
		if err != nil {
			return err
		}
		if configureRoutes && (rec.Active == nil || rec.Pending != nil) {
			return errors.New("finish jarvis install before connecting environments")
		}
		if err = installExecutable(exe, filepath.Join(p.bin, "jarvis")); err != nil || !configureRoutes {
			return err
		}
		dir := filepath.Join(p.data, "remote")
		if err = os.MkdirAll(dir, 0700); err != nil {
			return err
		}
		marker := filepath.Join(dir, "direct-network-configured")
		if _, err = os.Stat(marker); errors.Is(err, os.ErrNotExist) {
			if err = p.reconcile("routes", *rec.Active); err != nil {
				return err
			}
			return os.WriteFile(marker, nil, 0600)
		}
		return err
	}()
	if err != nil {
		return err
	}
	return p.startAgent(home)
}

func readCode(in *bufio.Reader) (string, error) {
	fmt.Fprint(os.Stderr, "Pairing code: ")
	// stty operates on stdin on both supported platforms. Restore the exact
	// terminal settings, including when a user interrupts the prompt.
	stty := func(arg string) *exec.Cmd { cmd := exec.Command("stty", arg); cmd.Stdin = os.Stdin; return cmd }
	if settings, err := stty("-g").Output(); err == nil {
		restore := strings.TrimSpace(string(settings))
		if err := stty("-echo").Run(); err != nil {
			return "", err
		}
		done := make(chan os.Signal, 1)
		signal.Notify(done, os.Interrupt, syscall.SIGTERM)
		defer func() { signal.Stop(done); close(done); stty(restore).Run(); fmt.Fprintln(os.Stderr) }()
		go func() {
			if _, ok := <-done; ok {
				stty(restore).Run()
				os.Exit(1)
			}
		}()
	}
	line, err := in.ReadString('\n')
	if err != nil && !(err == io.EOF && line != "") {
		return "", err
	}
	return strings.TrimSpace(line), nil
}

func (p paths) remoteCommand(home string, args []string) error {
	if os.Geteuid() == 0 {
		return errors.New("run jarvis as your developer account")
	}
	if args[0] == "remote-agent" && len(args) == 2 && filepath.IsAbs(args[1]) {
		ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer cancel()
		p = pathsFor(args[1])
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		sum, err := digest(exe)
		if err != nil {
			return err
		}
		return remote.Run(ctx, p.store, p.data, fmt.Sprintf("%x", sum))
	}
	in := bufio.NewReader(os.Stdin)
	var c remote.Command
	var err error
	switch {
	case (args[0] == "connect" || args[0] == "disconnect") && len(args) == 2:
		c.Action = args[0]
		c.Endpoint, err = remote.Endpoint(args[1])
	case args[0] == "remote" && len(args) >= 2 && len(args) <= 3 && args[1] == "enable":
		c.Action = "enable"
		state, e := remote.Load(p.store)
		if e != nil {
			return e
		}
		c.Endpoint, err = listenAddress(args[2:], state.Listen, in)
	case args[0] == "remote" && len(args) == 2 && args[1] == "disable":
		c.Action = "disable"
	default:
		return errors.New("use jarvis remote enable [ip[:port]], jarvis remote disable, jarvis connect <ip>:<port>, or jarvis disconnect <ip>:<port>")
	}
	if err != nil {
		return err
	}
	if err = p.prepareAgent(home, true); err != nil {
		return err
	}
	if c.Action == "connect" {
		c.Code, err = readCode(in)
		if err != nil {
			return err
		}
	}
	// Serialize system trust and privileged socket operations across client commands.
	lock, err := os.OpenFile(filepath.Join(p.data, "remote", "command.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	state, err := remote.Load(p.store)
	if err != nil {
		return err
	}
	if c.Action == "enable" {
		if state.Listen != "" && state.Listen != c.Endpoint {
			return fmt.Errorf("already listening on %s; disable it before choosing another address", state.Listen)
		}
		ap, _ := netip.ParseAddrPort(c.Endpoint)
		if !ap.Addr().IsGlobalUnicast() || ap.Port() == 80 || ap.Port() == 443 {
			return errors.New("choose a LAN interface address and a control port distinct from 80 and 443")
		}
		if err = host.DirectPorts(p.data, ap.Addr().String()); err != nil {
			if state.Listen == "" {
				err = errors.Join(err, host.DirectPorts(p.data, ""))
			}
			return err
		}
	}
	if c.Action == "disconnect" {
		authority := state.Peers[c.Endpoint].Authority
		for ep, peer := range state.Peers {
			if ep != c.Endpoint && peer.Authority == authority {
				authority = ""
				break
			}
		}
		if authority != "" {
			if err = p.peerTrust(authority, true); err != nil {
				return err
			}
		}
	}
	result, err := remote.Call(p.data, c)
	if err != nil {
		if c.Action == "enable" && state.Listen == "" {
			err = errors.Join(err, host.DirectPorts(p.data, ""))
		}
		return err
	}
	switch c.Action {
	case "enable":
		fmt.Printf("On the other machine, run:\n  jarvis connect %s\nPairing code (valid for 10 minutes):\n%s\n", c.Endpoint, result.Code)
	case "disable":
		if err = host.DirectPorts(p.data, ""); err != nil {
			return err
		}
		fmt.Println("Remote access is off.")
	case "connect":
		paired, err := remote.Load(p.store)
		if err != nil {
			return err
		}
		authority := paired.Peers[c.Endpoint].Authority
		if err = p.peerTrust(authority, false); err != nil {
			return err
		}
		if _, err = remote.Call(p.data, remote.Command{Action: "trust", Endpoint: c.Endpoint, Code: remote.AuthorityID(authority)}); err != nil {
			return err
		}
		fmt.Println("Connected to", c.Endpoint)
	case "disconnect":
		fmt.Println("Disconnected from", c.Endpoint)
	}
	return nil
}

func (p paths) listEnvironments(w io.Writer, active *registry.State) error {
	state, err := remote.Load(p.store)
	if err != nil {
		return err
	}
	if len(state.Peers) == 0 {
		return listSites(w, active)
	}
	status, _ := remote.Call(p.data, remote.Command{Action: "status"})
	if active != nil && len(active.Sites) > 0 {
		fmt.Fprintln(w, "Local environment")
		if err = listSites(w, active); err != nil {
			return err
		}
	}
	t := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(t, "REMOTE ENVIRONMENT\tURL\tPHP\tSTATUS")
	for _, endpoint := range remote.SortedKeys(state.Peers) {
		peer := state.Peers[endpoint]
		availability := "offline"
		if status.Online[endpoint] {
			availability = "online"
		}
		if len(peer.Sites) == 0 {
			fmt.Fprintf(t, "%s\t—\t—\t%s\n", endpoint, availability)
		}
		for _, n := range remote.SortedKeys(peer.Sites) {
			info := availability
			if !peer.Trusted {
				info = "pair again"
			} else if owner := state.Owners[n]; owner != endpoint {
				if owner == "" {
					owner = "local"
				}
				info += " (conflict, served by " + owner + ")"
			}
			fmt.Fprintf(t, "%s\thttps://%s.test\t%s\t%s\n", endpoint, n, peer.Sites[n], info)
		}
	}
	return t.Flush()
}

func (p paths) peerTrust(authority string, remove bool) error {
	parse := remote.PeerCA
	if remove {
		parse = remote.ParseSavedAuthority
	}
	cert, err := parse(authority)
	if err != nil {
		return err
	}
	id := fmt.Sprintf("%x", sha256.Sum256(cert.Raw))
	// system trust installers consume a file. Never pass a private key.
	f, err := os.CreateTemp(filepath.Join(p.data, "remote"), "site-authority-*.crt")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(authority)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return host.PeerTrust(f.Name(), id, remove)
}
