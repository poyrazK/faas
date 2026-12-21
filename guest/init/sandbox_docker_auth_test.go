package main

// adr: 20261207161113 §12 — egress_trust's docker_auths go into the session
// user's and root's Docker configs as base64(username:placeholder), keeping
// their other entries and pinning each registry past a credential store,
// with Docker Hub under its legacy index key, and the session CA lands in
// certs.d for every brokered host.

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentproxy"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func TestSandboxEgressTrustWritesDockerLogins(t *testing.T) {
	f := newSandboxFixture(t)
	root := t.TempDir()
	f.srv.fsRoot = root
	home := f.srv.home
	if err := os.MkdirAll(filepath.Join(home, ".docker"), 0o700); err != nil {
		t.Fatal(err)
	}
	existing := `{"auths":{"registry.mine.dev":{"auth":"bWU6cGFzcw=="}},"credsStore":"desktop","currentContext":"default"}`
	if err := os.WriteFile(filepath.Join(home, ".docker/config.json"), []byte(existing), 0o600); err != nil {
		t.Fatal(err)
	}
	hubHosts := []string{"auth.docker.io", "index.docker.io", "registry-1.docker.io"}
	caPEM, _, err := agentproxy.NewSessionCA("sb-1", append([]string{"ghcr.io"}, hubHosts...), time.Now(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	ghcr, hub := "gregale_ph_abcdefghijklmnopqrstuvwxyz234567", "gregale_ph_234567abcdefghijklmnopqrstuvwxyz"
	req := sandboxproto.Request{Op: sandboxproto.OpEgressTrust, EgressCA: caPEM, DockerAuths: []sandboxproto.DockerAuth{
		{Registry: "ghcr.io", Username: "octo", Placeholder: ghcr, Hosts: []string{"ghcr.io"}},
		{Registry: "docker.io", Username: "hubuser", Placeholder: hub, Hosts: hubHosts},
	}}
	for range 2 {
		if res := f.call(t, req, nil, nil); res.err != nil {
			t.Fatal(res.err)
		}
	}
	type config struct {
		Auths          map[string]struct{ Auth string } `json:"auths"`
		CredHelpers    map[string]string                `json:"credHelpers"`
		CredsStore     string                           `json:"credsStore"`
		CurrentContext string                           `json:"currentContext"`
	}
	read := func(path string) config {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var c config
		if err := json.Unmarshal(b, &c); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		return c
	}
	auth := func(user, ph string) string { return base64.StdEncoding.EncodeToString([]byte(user + ":" + ph)) }
	user := read(filepath.Join(home, ".docker/config.json"))
	if user.Auths["ghcr.io"].Auth != auth("octo", ghcr) || user.Auths["https://index.docker.io/v1/"].Auth != auth("hubuser", hub) ||
		user.Auths["registry.mine.dev"].Auth != "bWU6cGFzcw==" || user.CurrentContext != "default" || user.CredsStore != "desktop" {
		t.Fatalf("user config = %+v", user)
	}
	if h, ok := user.CredHelpers["ghcr.io"]; !ok || h != "" {
		t.Fatalf("ghcr.io is not pinned to the file past credsStore: %v", user.CredHelpers)
	}
	rootCfg := read(filepath.Join(root, "root/.docker/config.json"))
	if len(rootCfg.Auths) != 2 || rootCfg.Auths["ghcr.io"].Auth != auth("octo", ghcr) || len(rootCfg.CredHelpers) != 0 {
		t.Fatalf("root config = %+v", rootCfg)
	}
	for _, host := range append([]string{"ghcr.io"}, hubHosts...) {
		if got, err := os.ReadFile(filepath.Join(root, "etc/docker/certs.d", host, "ca.crt")); err != nil || string(got) != caPEM {
			t.Fatalf("certs.d %s = %q %v", host, got, err)
		}
	}
}

func TestDockerAuthsValidation(t *testing.T) {
	caPEM, _, err := agentproxy.NewSessionCA("sb-1", []string{"ghcr.io"}, time.Now(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	ph := "gregale_ph_abcdefghijklmnopqrstuvwxyz234567"
	for name, a := range map[string]sandboxproto.DockerAuth{
		"path in registry":  {Registry: "ghcr.io/../../etc", Username: "u", Placeholder: ph, Hosts: []string{"ghcr.io"}},
		"colon in username": {Registry: "ghcr.io", Username: "u:x", Placeholder: ph, Hosts: []string{"ghcr.io"}},
		"not a placeholder": {Registry: "ghcr.io", Username: "u", Placeholder: "real-secret-value", Hosts: []string{"ghcr.io"}},
		"traversal host":    {Registry: "ghcr.io", Username: "u", Placeholder: ph, Hosts: []string{".."}},
		"no hosts":          {Registry: "ghcr.io", Username: "u", Placeholder: ph},
	} {
		req := sandboxproto.Request{Op: sandboxproto.OpEgressTrust, EgressCA: caPEM, DockerAuths: []sandboxproto.DockerAuth{a}}
		if err := req.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// adr: 20261207161113 §12 — egress_trust runs again on every resume: a login
// the user wrote for a brokered registry stays, and an earlier placeholder
// is replaced.
func TestWriteDockerConfigKeepsTheUsersLogin(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".docker"), 0o700); err != nil {
		t.Fatal(err)
	}
	enc := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	oldPH, newPH := "gregale_ph_abcdefghijklmnopqrstuvwxyz234567", "gregale_ph_234567abcdefghijklmnopqrstuvwxyz"
	existing := `{"auths":{"ghcr.io":{"auth":"` + enc("me:ghp_personal") + `"},"quay.io":{"auth":"` + enc("robot:"+oldPH) + `"}}}`
	path := filepath.Join(home, ".docker/config.json")
	if err := os.WriteFile(path, []byte(existing), 0o600); err != nil {
		t.Fatal(err)
	}
	auths := []sandboxproto.DockerAuth{
		{Registry: "ghcr.io", Username: "octo", Placeholder: newPH, Hosts: []string{"ghcr.io"}},
		{Registry: "quay.io", Username: "robot", Placeholder: newPH, Hosts: []string{"quay.io"}},
	}
	if err := writeDockerConfig(home, auths, -1); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var c struct {
		Auths map[string]struct{ Auth string } `json:"auths"`
	}
	if err := json.Unmarshal(b, &c); err != nil {
		t.Fatal(err)
	}
	if c.Auths["ghcr.io"].Auth != enc("me:ghp_personal") || c.Auths["quay.io"].Auth != enc("robot:"+newPH) {
		t.Fatalf("auths = %+v", c.Auths)
	}
}

// The session user owns its home: a .docker or a temp file linked out of it
// is never written through.
func TestWriteDockerConfigStaysInsideHome(t *testing.T) {
	auths := []sandboxproto.DockerAuth{{Registry: "ghcr.io", Username: "octo",
		Placeholder: "gregale_ph_abcdefghijklmnopqrstuvwxyz234567", Hosts: []string{"ghcr.io"}}}
	home, outside := t.TempDir(), t.TempDir()
	if err := os.Symlink(outside, filepath.Join(home, ".docker")); err != nil {
		t.Fatal(err)
	}
	if err := writeDockerConfig(home, auths, -1); err == nil {
		t.Fatal("wrote through a .docker linked out of home")
	}
	if left, _ := os.ReadDir(outside); len(left) != 0 {
		t.Fatalf("files outside home: %v", left)
	}
	home = t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".docker"), 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(outside, "victim")
	if err := os.WriteFile(target, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(home, ".docker/config.json.gregale")); err != nil {
		t.Fatal(err)
	}
	if err := writeDockerConfig(home, auths, -1); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(target); string(got) != "keep" {
		t.Fatalf("the linked file was written: %q", got)
	}
	if fi, err := os.Lstat(filepath.Join(home, ".docker/config.json")); err != nil || !fi.Mode().IsRegular() {
		t.Fatalf("config.json = %v %v", fi, err)
	}
}
