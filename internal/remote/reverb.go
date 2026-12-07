package remote

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"jarvis/internal/registry"
)

// Exec preserves the PID when the PHP shim hands control to Artisan.
func RecordReverb(data string, site registry.Site) error {
	dir := filepath.Join(data, "reverb", site.Name)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, strconv.Itoa(os.Getpid())), nil, 0600)
}
func reverbPorts(data string, site registry.Site) []uint16 {
	dir := filepath.Join(data, "reverb", site.Name)
	entries, _ := os.ReadDir(dir)
	var ports []uint16
	bin := "/usr/bin/lsof"
	if runtime.GOOS == "darwin" {
		bin = "/usr/sbin/lsof"
	}
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 1 {
			continue
		}
		if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
			os.Remove(filepath.Join(dir, entry.Name()))
			continue
		}
		// Check process and project again in case a stale PID has been reused.
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		// Confirm the process still belongs to PHP in the registered project.
		out, _ := exec.CommandContext(ctx, bin, "-nP", "-a", "-p", entry.Name(), "-d", "cwd", "-Fcnt").Output()
		cancel()
		if !strings.Contains(string(out), "\ncphp") || !strings.Contains(string(out), "\nn"+site.Project+"\n") {
			continue
		}
		// Only inspect TCP listeners. Connected client sockets can have arbitrary peer ports.
		ctx, cancel = context.WithTimeout(context.Background(), time.Second)
		out, _ = exec.CommandContext(ctx, bin, "-nP", "-a", "-p", entry.Name(), "-iTCP", "-sTCP:LISTEN", "-Fn").Output()
		cancel()
		for _, line := range strings.Split(string(out), "\n") {
			ap, err := netip.ParseAddrPort(strings.TrimPrefix(line, "n"))
			if err == nil && ap.Addr().Unmap().IsLoopback() {
				ports = append(ports, ap.Port())
			}
		}
	}
	return ports
}
