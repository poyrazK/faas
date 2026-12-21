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
	"strings"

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
	rootHome := filepath.Join(s.fsRoot, sandboxRootHome)
	//nolint:forbidigo // a fixed guest path guest-init owns
	if err := os.MkdirAll(rootHome, 0o700); err != nil {
		return err
	}
	if err := writeDockerConfig(rootHome, auths, -1); err != nil {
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
// there: a login the user wrote for a registry stays, and only a missing
// entry or an earlier placeholder is written. A credential store configured
// for every registry would hide the auths, so each written registry is
// pinned to the file. owner >= 0 owns what it creates; guest-init is root,
// so root's config passes -1. The session user controls its home, and this
// runs again after its code has: every path goes through an os.Root on
// home, which follows no link out of it.
func writeDockerConfig(home string, auths []sandboxproto.DockerAuth, owner int) error {
	root, err := os.OpenRoot(home)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	const dir = ".docker"
	if err := root.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	path := dir + "/config.json"
	cfg := map[string]json.RawMessage{}
	if cur, err := root.ReadFile(path); err == nil && len(bytes.TrimSpace(cur)) > 0 {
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
		if cur, ok := entries[key]; ok && !dockerAuthIsPlaceholder(cur) {
			continue
		}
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
	// A leftover or planted temp file is replaced, never written through.
	tmp := path + ".gregale"
	if err := root.Remove(tmp); err != nil && !os.IsNotExist(err) {
		return err
	}
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(out, '\n'))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if owner >= 0 {
		for _, p := range []string{dir, tmp} {
			if err := root.Lchown(p, owner, owner); err != nil {
				return err
			}
		}
	}
	return root.Rename(tmp, path)
}

// dockerAuthIsPlaceholder reports whether a Docker config auths entry is one
// guest-init wrote: its password is a placeholder.
func dockerAuthIsPlaceholder(entry json.RawMessage) bool {
	var e struct {
		Auth string `json:"auth"`
	}
	if json.Unmarshal(entry, &e) != nil {
		return false
	}
	raw, err := base64.StdEncoding.DecodeString(e.Auth)
	if err != nil {
		return false
	}
	_, password, ok := strings.Cut(string(raw), ":")
	return ok && strings.HasPrefix(password, api.SandboxCredentialPlaceholderPrefix)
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
