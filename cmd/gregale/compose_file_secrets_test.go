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
	write("compose.yaml", `services:
  web:
    image: nginx:1.27
    secrets: [db_password, {source: tls_key, target: key.pem}, missing]
secrets:
  db_password: {file: ./secrets/db.txt}
  tls_key: {file: ./secrets/key.pem}
  unused: {file: ./secrets/unused.txt}
  missing: {file: ./secrets/missing.txt}
  from_env: {environment: X}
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
	if containsSuffix(got.paths, "unused.txt") {
		t.Errorf("an unused secret file is excluded: %v", got.paths)
	}

	write("secrets/db.txt", "bin\x00ary")
	if _, err := composeFileSecrets(root, nil); err == nil || !strings.Contains(err.Error(), "not text") {
		t.Fatalf("binary file err = %v", err)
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
