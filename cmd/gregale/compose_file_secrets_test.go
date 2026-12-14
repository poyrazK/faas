package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestComposeFileSecrets(t *testing.T) {
	root := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(".env", "SECRETS_DIR=./secrets\n")
	write("compose.yaml", `services:
  web:
    image: nginx:1.27
    ports: [80]
    secrets: [db_password, {source: tls_key, target: key.pem}, missing, outside]
  worker:
    image: nginx:1.27
    expose: [8080]
    secrets: [db_password]
secrets:
  db_password: {file: "${SECRETS_DIR}/db.txt"}
  tls_key: {file: ./secrets/key.pem}
  unused: {file: ./secrets/unused.txt}
  missing: {file: ./secrets/missing.txt}
  outside: {file: ../../.ssh/id_ed25519}
`)
	write("secrets/db.txt", "hunter2\n")
	write("secrets/key.pem", "-----BEGIN KEY-----\n")
	write("secrets/unused.txt", "never sent")
	got, err := composeFileSecrets(root, []secretsPair{{Key: "COMPOSE_SECRET_TLS_KEY", Value: "given"}})
	if err != nil {
		t.Fatal(err)
	}
	if want := []secretsPair{{Key: "COMPOSE_SECRET_DB_PASSWORD", Value: "hunter2\n"}}; !reflect.DeepEqual(got.pairs, want) {
		t.Fatalf("pairs = %+v, want %+v", got.pairs, want)
	}
	for _, name := range []string{"db.txt", "key.pem", "missing.txt"} {
		if !containsSuffix(got.paths, filepath.Join("secrets", name)) {
			t.Errorf("paths %v lack %s", got.paths, name)
		}
	}
	if containsSuffix(got.paths, "unused.txt") || containsSuffix(got.paths, "id_ed25519") {
		t.Errorf("an unused or outside file is read: %v", got.paths)
	}
	owners := got.addTo(nil)
	if !owners.targets("web", "COMPOSE_SECRET_TLS_KEY") || owners.targets("worker", "COMPOSE_SECRET_TLS_KEY") || !owners.targets("worker", "COMPOSE_SECRET_DB_PASSWORD") {
		t.Fatalf("owners = %v", owners)
	}

	write("secrets/db.txt", "bin\x00ary")
	if _, err := composeFileSecrets(root, nil); err == nil || !strings.Contains(err.Error(), "not text") {
		t.Fatalf("binary file err = %v", err)
	}

	outside := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(outside, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, "secrets/db.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "secrets/db.txt")); err != nil {
		t.Fatal(err)
	}
	if _, err := composeFileSecrets(root, nil); err == nil || !strings.Contains(err.Error(), "outside the project") {
		t.Fatalf("symlink out of the project err = %v", err)
	}
}

func containsSuffix(paths []string, suffix string) bool {
	for _, path := range paths {
		if strings.HasSuffix(path, suffix) {
			return true
		}
	}
	return false
}
