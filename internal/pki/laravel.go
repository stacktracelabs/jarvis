package pki

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Laravel Vite and Reverb both discover certificates in this user directory.
// Publish links only. Foreign keys, certificates and configuration are never replaced.
func PublishLaravelCertificates(home, data string, sites map[string]string) error {
	dir := filepath.Join(home, ".config", "valet")
	certs := filepath.Join(dir, "Certificates")
	if len(sites) == 0 {
		if _, err := os.Stat(certs); errors.Is(err, os.ErrNotExist) {
			return nil
		}
	}
	if err := os.MkdirAll(certs, 0700); err != nil {
		return err
	}
	config := filepath.Join(dir, "config.json")
	payload, err := os.ReadFile(config)
	if errors.Is(err, os.ErrNotExist) {
		f, e := os.OpenFile(config, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			return e
		}
		_, e = f.WriteString("{\"tld\":\"test\"}\n")
		ce := f.Close()
		if e != nil {
			return e
		}
		if ce != nil {
			return ce
		}
	} else if err != nil {
		return err
	} else {
		var existing struct {
			TLD string `json:"tld"`
		}
		if json.NewDecoder(bytes.NewReader(payload)).Decode(&existing) != nil || existing.TLD != "test" {
			return fmt.Errorf("existing Laravel development configuration %s does not use .test", config)
		}
	}
	prefix := filepath.Join(data, "pki", "sites") + string(os.PathSeparator)
	entries, err := os.ReadDir(certs)
	if err != nil {
		return err
	}
	desired := map[string]string{}
	for host, gen := range sites {
		desired[host+".crt"] = filepath.Join(gen, "cert.pem")
		desired[host+".key"] = filepath.Join(gen, "key.pem")
	}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".test.key") && !strings.HasSuffix(name, ".test.crt") {
			continue
		}
		path := filepath.Join(certs, name)
		old, e := os.Readlink(path)
		if e != nil || !strings.HasPrefix(old, prefix) {
			if _, wanted := desired[name]; wanted {
				return fmt.Errorf("existing certificate entry %s belongs to another installation", path)
			}
			continue
		}
		if old == desired[name] {
			delete(desired, name)
			continue
		}
		if _, ok := desired[name]; !ok {
			if err = os.Remove(path); err != nil {
				return err
			}
			continue
		}
		// A rename leaves the previous certificate usable until its replacement is ready.
		stage, err := os.MkdirTemp(certs, ".jarvis-")
		if err != nil {
			return err
		}
		tmp := filepath.Join(stage, "link")
		err = os.Symlink(desired[name], tmp)
		if err == nil {
			err = os.Rename(tmp, path)
		}
		os.RemoveAll(stage)
		if err != nil {
			return err
		}
		delete(desired, name)
	}
	for name, target := range desired {
		if err := os.Symlink(target, filepath.Join(certs, name)); err != nil {
			return err
		}
	}
	return nil
}
