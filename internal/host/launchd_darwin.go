package host

import (
	"bytes"
	"crypto/sha256"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const plistMarker = "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<!-- Jarvis managed launch daemon -->\n"

type macJob struct {
	name, user string
	args       []string
	address    string
	port       string // launchd accepts each connection and passes it to stdin/stdout.
}

func (j macJob) label() string  { return "local.jarvis." + j.name }
func (j macJob) path() string   { return filepath.Join(macDaemons, j.label()+".plist") }
func (j macJob) target() string { return "system/" + j.label() }

func plistString(s string) string {
	var out bytes.Buffer
	xml.EscapeText(&out, []byte(s))
	return "<string>" + out.String() + "</string>"
}

func (j macJob) plist() []byte {
	var b strings.Builder
	b.WriteString(plistMarker + `<plist version="1.0"><dict>` + "\n")
	key := func(k, v string) { fmt.Fprintf(&b, "<key>%s</key>%s\n", k, v) }
	key("Label", plistString(j.label()))
	key("UserName", plistString(j.user))
	key("WorkingDirectory", plistString("/"))
	key("ProcessType", plistString("Background"))
	b.WriteString("<key>ProgramArguments</key><array>\n")
	for _, s := range j.args {
		b.WriteString(plistString(s) + "\n")
	}
	b.WriteString("</array>\n")
	if j.port == "" {
		key("RunAtLoad", "<true/>")
		key("KeepAlive", "<true/>")
	} else {
		key("inetdCompatibility", "<dict><key>Wait</key><false/></dict>")
		b.WriteString("<key>Sockets</key><dict><key>Listeners</key><array>\n")
		addresses := []string{"127.0.0.1", "::1"}
		if j.address != "" {
			addresses = []string{j.address}
		}
		for _, addr := range addresses {
			b.WriteString("<dict>\n")
			key("SockNodeName", plistString(addr))
			key("SockServiceName", plistString(j.port))
			key("SockType", plistString("stream"))
			b.WriteString("</dict>\n")
		}
		b.WriteString("</array></dict>\n")
	}
	b.WriteString("</dict></plist>\n")
	return []byte(b.String())
}

func (j macJob) status() (string, error) {
	raw, err := exec.Command("/bin/launchctl", "print", j.target()).CombinedOutput()
	if err != nil {
		if strings.Contains(string(raw), "Could not find service") {
			return "", nil
		}
		return "", fmt.Errorf("query %s: %w: %s", j.target(), err, raw)
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.TrimSpace(line) == "path = "+j.path() {
			return string(raw), nil
		}
	}
	return "", fmt.Errorf("launchd already has a foreign job named %s", j.label())
}

func launchMac(action string, args ...string) error {
	return adminMac(nil, "/bin/launchctl", append([]string{action}, args...)...)
}

func (j macJob) ensure(config []byte, diskChanged bool, health func() bool) error {
	status, err := j.status()
	if err != nil {
		return err
	}
	plist := j.plist()
	changed, err := putRootFile(j.path(), plist, []byte(plistMarker))
	if err != nil {
		return err
	}
	// Receipts are published only after launchd accepted the action and the
	// service passed its probe. Interrupted replacements get replayed.
	receipt := filepath.Join(macRun, j.name+".applied")
	jobHash := fmt.Sprintf("%x", sha256.Sum256(plist))
	configHash := fmt.Sprintf("%x", sha256.Sum256(config))
	last, readErr := os.ReadFile(receipt)
	if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
		return readErr
	}
	want := jobHash + " " + configHash + "\n"
	if status != "" && (changed || !strings.HasPrefix(string(last), jobHash+" ")) {
		if err := launchMac("bootout", j.target()); err != nil {
			return err
		}
		status = ""
	}
	switch {
	case status == "":
		if err := launchMac("enable", j.target()); err != nil {
			return err
		}
		if err := launchMac("bootstrap", "system", j.path()); err != nil {
			return fmt.Errorf("bootstrap %s (check for conflicting listeners): %w", j.label(), err)
		}
		fmt.Fprintln(os.Stderr, "Started", j.label())
	case j.port == "" && !strings.Contains(status, "state = running"):
		if err := launchMac("kickstart", "-k", j.target()); err != nil {
			return err
		}
		fmt.Fprintln(os.Stderr, "Restarted", j.label())
	case (diskChanged || string(last) != want) && j.port == "":
		if j.name == "nginx" {
			if err := launchMac("kill", "SIGHUP", j.target()); err != nil {
				return err
			}
		} else if err := launchMac("kickstart", "-k", j.target()); err != nil {
			return err
		}
		fmt.Fprintln(os.Stderr, "Reloaded", j.label())
	case j.port == "" && !health():
		// bootout allows an nginx master to unlink its Unix listeners before
		// relaunching. A forced kickstart can leave its sockets on disk.
		if err := launchMac("bootout", j.target()); err != nil {
			return err
		}
		if err := launchMac("bootstrap", "system", j.path()); err != nil {
			return err
		}
		fmt.Fprintln(os.Stderr, "Repaired", j.label())
	}
	for deadline := time.Now().Add(15 * time.Second); !health(); {
		if time.Now().After(deadline) {
			return fmt.Errorf("%s failed its readiness check; inspect launchctl print %s and %s", j.label(), j.target(), macRun)
		}
		time.Sleep(150 * time.Millisecond)
	}
	_, err = writeMacFile(receipt, []byte(want))
	return err
}

// Inspect only listeners that conflict with our requested loopback endpoints.
// Kernel socket ownership remains the final arbiter if another process races.
func (j macJob) checkPort(proto, port string) error {
	status, err := j.status()
	if err != nil {
		return err
	}
	owner := ""
	if status != "" {
		if j.port != "" {
			owner = "1"
		} else {
			for _, line := range strings.Split(status, "\n") {
				if pid, ok := strings.CutPrefix(strings.TrimSpace(line), "pid = "); ok {
					owner = pid
					break
				}
			}
		}
	}
	args := []string{"--", "/usr/sbin/lsof", "-nP", "-a", "-i" + proto + ":" + port, "-Fpcn"}
	if proto == "TCP" {
		args = append(args, "-sTCP:LISTEN")
	}
	cmd := exec.Command("/usr/bin/sudo", args...)
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if err != nil && !(errors.As(err, &exit) && exit.ExitCode() == 1 && len(out) == 0) {
		return fmt.Errorf("inspect %s port %s: %w: %s", proto, port, err, strings.TrimSpace(string(out)))
	}
	pid, name := "", ""
	for _, line := range strings.Split(string(out), "\n") {
		if len(line) < 2 {
			continue
		}
		switch line[0] {
		case 'p':
			pid = line[1:]
		case 'c':
			name = line[1:]
		case 'n':
			addr := strings.TrimSuffix(line[1:], ":"+port)
			if (addr == "*" || addr == "127.0.0.1" || addr == "[::1]" || addr == "[::]" || addr == "0.0.0.0") && pid != owner {
				return fmt.Errorf("%s (%s, pid %s) already holds %s %s; stop or reconfigure that listener before running Jarvis", name, line[1:], pid, proto, port)
			}
		}
	}
	return nil
}

func RemoteService(executable, home, revision string, healthy func() bool) error {
	u, err := developer()
	if err != nil {
		return err
	}
	job := macJob{name: "remote", user: u.Username, args: []string{executable, "remote-agent", home}}
	return job.ensure([]byte(revision), false, healthy)
}
