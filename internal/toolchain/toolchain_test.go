package toolchain

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCompatibleLTSSelection(t *testing.T) {
	index := []byte(`[
	 {"version":"v24.15.0","lts":"K","files":["linux-arm64","osx-x64-tar"]},
	 {"version":"v27.0.0","lts":false,"files":["linux-arm64"]},
	 {"version":"v26.3.0","lts":"L","files":["linux-arm64"]},
	 {"version":"v26.10.0","lts":"L","files":["linux-arm64","osx-arm64-tar"]},
	 {"version":"v28.0.0-rc.1","lts":"X","files":["linux-arm64"]}
	]`)
	for _, tt := range []struct{ os, arch, want string }{
		{"linux", "arm64", "v26.10.0"}, {"darwin", "x64", "v24.15.0"}, {"darwin", "arm64", "v26.10.0"},
	} {
		got, err := selectLTS(index, tt.os, tt.arch)
		if err != nil || got != tt.want {
			t.Errorf("%s/%s: %s %v", tt.os, tt.arch, got, err)
		}
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "node-version")
	if err := os.WriteFile(path, []byte("v24.15.0\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := selectedNode(dir); err != nil || got != "v24.15.0" {
		t.Fatalf("saved branch: %q %v", got, err)
	}
	if err := os.WriteFile(path, []byte("../other"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := selectedNode(dir); err == nil {
		t.Fatal("accepted invalid persisted release")
	}
}

func TestReleaseVerification(t *testing.T) {
	raw := []byte("test archive")
	digest := fmt.Sprintf("%x", sha256.Sum256(raw))
	manifest := []byte(digest + "  node.tar.gz\n")
	if got, err := releaseHash(manifest, "node.tar.gz"); err != nil || got != digest {
		t.Fatal(got, err)
	}
	if _, err := releaseHash(manifest, "other.tar.gz"); err == nil {
		t.Fatal("accepted wrong archive")
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write(raw) }))
	defer server.Close()
	saved := upstream
	upstream = server.Client()
	t.Cleanup(func() { upstream = saved })
	path := filepath.Join(t.TempDir(), "archive")
	if err := os.WriteFile(path, []byte("previous"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := cached(path, server.URL, strings.Repeat("0", 64), 100); err == nil {
		t.Fatal("accepted digest mismatch")
	}
	if b, _ := os.ReadFile(path); string(b) != "previous" {
		t.Fatal("failed download replaced previous contents")
	}
	if _, err := cached(path, server.URL, digest, 100); err != nil {
		t.Fatal(err)
	}
	server.Close()
	if _, err := cached(path, server.URL, digest, 100); err != nil {
		t.Fatalf("healthy cache required network: %v", err)
	}
	for _, tt := range []struct{ os, arch, name string }{
		{"linux", "amd64", "fnm-linux.zip"}, {"linux", "arm64", "fnm-arm64.zip"},
		{"darwin", "arm64", "fnm-macos.zip"}, {"darwin", "amd64", "fnm-macos.zip"},
	} {
		got, err := fnmAsset(tt.os, tt.arch)
		if err != nil || got.name != tt.name || len(got.hash) != 64 {
			t.Errorf("%s/%s: %v %v", tt.os, tt.arch, got, err)
		}
	}
}

func TestProfilesPreserveUserContents(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ZDOTDIR", home)
	dir := filepath.Join(home, "Jarvis tools' directory")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	login := filepath.Join(home, "login")
	const userText = "export ORIGINAL=kept"
	if err := os.WriteFile(login, []byte(userText), 0640); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(login, filepath.Join(home, ".bash_profile")); err != nil {
		t.Fatal(err)
	}
	if err := EnsureCLIPath(dir, home); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := EnsureProfiles(dir, home, "/path/to/php", Fnm{Executable: filepath.Join(home, "fnm"), Dir: dir}); err != nil {
			t.Fatal(err)
		}
	}
	// Updating only the CLI must preserve the configured PHP and fnm initialization.
	init := filepath.Join(dir, "shell-init.sh")
	before, err := os.ReadFile(init)
	if err != nil {
		t.Fatal(err)
	}
	if err := EnsureCLIPath(dir, home); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(init)
	if err != nil || string(after) != string(before) {
		t.Fatal("CLI update changed shell initialization", err)
	}
	for _, name := range []string{".bashrc", ".zshrc", "login"} {
		b, err := os.ReadFile(filepath.Join(home, name))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Count(string(b), profileMarker) != 1 {
			t.Errorf("duplicate marker in %s", name)
		}
		if name == "login" && !strings.HasPrefix(string(b), userText+"\n") {
			t.Fatal("lost original profile")
		}
	}
	if _, err := os.Readlink(filepath.Join(home, ".bash_profile")); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(login)
	if err != nil || info.Mode().Perm() != 0640 {
		t.Fatal("login profile permissions changed")
	}
}

func TestProfileInitializesEachShellOnce(t *testing.T) {
	php, err := exec.LookPath("php")
	if err != nil {
		t.Skip("requires guest PHP CLI")
	}
	// Resolve a possible Jarvis shim before switching HOME to the fixture.
	binary, err := exec.Command(php, "-n", "-r", "echo PHP_BINARY;").Output()
	if err != nil {
		t.Fatal(err)
	}
	php = string(binary)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ZDOTDIR", home)
	bin := filepath.Join(home, "local bin")
	if err := os.Mkdir(bin, 0700); err != nil {
		t.Fatal(err)
	}
	multi := filepath.Join(home, "fnm '$-shell")
	out, err := json.Marshal(map[string]string{"FNM_MULTISHELL_PATH": multi})
	if err != nil {
		t.Fatal(err)
	}
	counter := filepath.Join(home, "calls")
	fixture := "#!/bin/sh\necho called >> " + shellQuote(counter) + "\nprintf '%s' " + shellQuote(string(out)) + "\n"
	if err := os.WriteFile(filepath.Join(bin, "fnm"), []byte(fixture), 0700); err != nil {
		t.Fatal(err)
	}
	if err := EnsureProfiles(home, bin, php, Fnm{Executable: filepath.Join(bin, "fnm"), Dir: home}); err != nil {
		t.Fatal(err)
	}
	for _, shell := range []string{"bash", "zsh"} {
		t.Run(shell, func(t *testing.T) {
			exe, err := exec.LookPath(shell)
			if err != nil {
				t.Skipf("requires %s in guest", shell)
			}
			os.Remove(counter)
			rc := filepath.Join(home, "."+shell+"rc")
			cmd := exec.Command(exe, "-c", ". "+shellQuote(rc)+" && . "+shellQuote(rc)+" && printf '%s\\n%s' \"$FNM_MULTISHELL_PATH\" \"$PATH\"")
			output, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("%v: %s", err, output)
			}
			if !strings.HasPrefix(string(output), multi+"\n"+multi+"/bin:"+bin+":") {
				t.Fatalf("unexpected environment %q", output)
			}
			b, err := os.ReadFile(counter)
			if err != nil || string(b) != "called\n" {
				t.Fatalf("fnm initialization calls %q %v", b, err)
			}
		})
	}
}

func TestProfilePreservesActiveExternalFnm(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ZDOTDIR", home)
	t.Setenv("FNM_DIR", filepath.Join(home, "user store"))
	t.Setenv("FNM_MULTISHELL_PATH", filepath.Join(home, "active shell"))
	counter := filepath.Join(home, "external-fnm-called")
	exe := filepath.Join(home, "fnm")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\ntouch "+shellQuote(counter)+"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := EnsureProfiles(home, home, "/usr/bin/false", Fnm{Executable: exe, Dir: home, external: true}); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("/bin/bash", "-ec", `. "$HOME/.bashrc"; test "$FNM_DIR" = "$HOME/user store"; test "$FNM_MULTISHELL_PATH" = "$HOME/active shell"`)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if _, err := os.Stat(counter); !os.IsNotExist(err) {
		t.Fatal("external shell was initialized a second time", err)
	}
}
