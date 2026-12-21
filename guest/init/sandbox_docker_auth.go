package main

// Registry logins for a Docker session (ADR-20261207161113 §12):
// egress_trust's docker_auths go into the Docker config of the session user
// and of root, as base64(username:placeholder), and the session CA into
// Docker's certs.d for each brokered host, which dockerd reads on every
// pull. The egress proxy swaps the placeholder for the stored password on
// the registry's hosts; the guest never holds it.

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// sandboxDockerCertsDir is where dockerd looks up a registry's CAs.
const sandboxDockerCertsDir = "/etc/docker/certs.d"

// sandboxRootHome is root's home, whose Docker config a root command reads.
const sandboxRootHome = "/root"

// installDockerAuths writes auths into the Docker configs and caPEM into
// certs.d for each of their hosts.
func (s *sandboxServer) installDockerAuths(auths []sandboxproto.DockerAuth, caPEM []byte) error {
	if len(auths) == 0 {
		return nil
	}
	for _, a := range auths {
		for _, host := range a.Hosts {
			dir := filepath.Join(s.fsRoot, sandboxDockerCertsDir, host)
			//nolint:forbidigo // a fixed guest path guest-init owns
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return err
			}
			//nolint:forbidigo // a fixed guest path guest-init owns
			if err := os.WriteFile(filepath.Join(dir, "ca.crt"), caPEM, 0o644); err != nil {
				return err
			}
		}
	}
	if err := writeDockerConfig(filepath.Join(s.fsRoot, sandboxRootHome), auths, -1); err != nil {
		return fmt.Errorf("root's docker config: %w", err)
	}
	if s.home != "" {
		if err := writeDockerConfig(s.home, auths, s.owner); err != nil {
			return fmt.Errorf("the session user's docker config: %w", err)
		}
	}
	return nil
}

// writeDockerConfig adds auths to home/.docker/config.json, keeping what is
// there. A credential store configured for every registry would hide the
// auths, so each registry is pinned to the file. owner >= 0 owns what it
// creates; guest-init is root, so root's config passes -1.
func writeDockerConfig(home string, auths []sandboxproto.DockerAuth, owner int) error {
	dir := filepath.Join(home, ".docker")
	//nolint:forbidigo // the session user's own Docker config
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	path := filepath.Join(dir, "config.json")
	cfg := map[string]json.RawMessage{}
	//nolint:forbidigo // the session user's own Docker config
	if cur, err := os.ReadFile(path); err == nil && len(bytes.TrimSpace(cur)) > 0 {
		if err := json.Unmarshal(cur, &cfg); err != nil {
			return fmt.Errorf("%s is not a JSON object: %w", path, err)
		}
	} else if err != nil && !os.IsNotExist(err) {
		return err
	}
	entries := map[string]json.RawMessage{}
	if err := unmarshalField(cfg, "auths", &entries); err != nil {
		return err
	}
	helpers := map[string]string{}
	if err := unmarshalField(cfg, "credHelpers", &helpers); err != nil {
		return err
	}
	var store string
	if err := unmarshalField(cfg, "credsStore", &store); err != nil {
		return err
	}
	for _, a := range auths {
		key := api.DockerConfigAuthKey(a.Registry)
		auth, _ := json.Marshal(map[string]string{"auth": base64.StdEncoding.EncodeToString([]byte(a.Username + ":" + a.Placeholder))})
		entries[key] = auth
		// An empty helper sends this registry to the file's auths.
		if _, pinned := helpers[key]; pinned || store != "" {
			helpers[key] = ""
		}
	}
	cfg["auths"], _ = json.Marshal(entries)
	if len(helpers) > 0 {
		cfg["credHelpers"], _ = json.Marshal(helpers)
	}
	out, err := json.MarshalIndent(cfg, "", "\t")
	if err != nil {
		return err
	}
	tmp := path + ".gregale"
	//nolint:forbidigo // the session user's own Docker config
	if err := os.WriteFile(tmp, append(out, '\n'), 0o600); err != nil {
		return err
	}
	if owner >= 0 {
		for _, p := range []string{dir, tmp} {
			//nolint:forbidigo // the session user's own Docker config
			if err := os.Lchown(p, owner, owner); err != nil {
				return err
			}
		}
	}
	//nolint:forbidigo // the session user's own Docker config
	return os.Rename(tmp, path)
}

// unmarshalField decodes cfg[name] into v when it is set.
func unmarshalField(cfg map[string]json.RawMessage, name string, v any) error {
	raw, ok := cfg[name]
	if !ok || string(raw) == "null" {
		return nil
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return fmt.Errorf("docker config %s: %w", name, err)
	}
	return nil
}
