package remote

import (
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

func (s State) hosts() (string, error) {
	var b strings.Builder
	for _, n := range SortedKeys(s.Owners) {
		peer := s.Owners[n]
		if !s.Peers[peer].Trusted {
			continue
		}
		addr, err := netip.ParseAddrPort(peer)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&b, "%s %s.test\n", addr.Addr(), n)
	}
	return b.String(), nil
}
func (a *agent) publishDNS() error {
	content, err := a.state.hosts()
	if err != nil {
		return err
	}
	if a.dnsReady && a.dnsApplied == content {
		return nil
	}
	dir := filepath.Join(a.data, "remote")
	path := filepath.Join(dir, "hosts")
	old, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if string(old) != content || err != nil {
		a.dnsReady = false
		if err := writeFile(path, []byte(content)); err != nil {
			return err
		}
	}
	// Reload even after an agent restart: an earlier process may have crashed after rename.
	b, err := os.ReadFile(filepath.Join(dir, "dns.pid"))
	if err != nil {
		return err
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid <= 1 {
		return fmt.Errorf("invalid dnsmasq PID")
	}
	command, err := exec.Command("ps", "-p", strconv.Itoa(pid), "-o", "comm=").Output()
	if err != nil || filepath.Base(strings.TrimSpace(string(command))) != "dnsmasq" {
		return fmt.Errorf("Jarvis DNS process is unavailable")
	}
	if err = syscall.Kill(pid, syscall.SIGHUP); err != nil {
		return err
	}
	a.dnsApplied = content
	a.dnsReady = true
	return nil
}
