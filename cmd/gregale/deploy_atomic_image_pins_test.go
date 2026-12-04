package main_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/oci"
)

// An atomic release pins each registry tag to the digest it names now; a
// digest reference and a --local-images upload need no pin
// (ADR-20261019120004 amendment 1).
func TestResolveAtomicImagePins(t *testing.T) {
	dir := t.TempDir()
	digest := "ghcr.io/acme/web@sha256:" + strings.Repeat("a", 64)
	compose := `services:
  web:
    image: ghcr.io/acme/api:1.4
    ports: ["8080:8080"]
  pinned:
    image: ` + digest + `
    ports: ["8081:8081"]
  admin:
    image: admin:dev
    ports: ["8082:8082"]
`
	if err := os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte(compose), 0o600); err != nil {
		t.Fatal(err)
	}
	indexPin := "ghcr.io/acme/api@sha256:" + strings.Repeat("b", 64)
	var asked []string
	resolve := func(ref string) (oci.ImageResolution, error) {
		asked = append(asked, ref)
		return oci.ImageResolution{SourceReference: indexPin, Reference: "ghcr.io/acme/api@sha256:" + strings.Repeat("c", 64)}, nil
	}
	pins, err := main.ResolveAtomicImagePinsForTest(context.Background(), dir, map[string]bool{"admin": true}, resolve)
	if err != nil {
		t.Fatal(err)
	}
	if len(pins) != 1 || pins["web"].Digest != indexPin || pins["web"].Image != "ghcr.io/acme/api:1.4" {
		t.Fatalf("pins = %v, want web pinned to the tag's own digest", pins)
	}
	if len(asked) != 1 || asked[0] != "ghcr.io/acme/api:1.4" {
		t.Fatalf("resolved %v, want only the registry tag", asked)
	}

	failing := func(string) (oci.ImageResolution, error) {
		return oci.ImageResolution{}, errors.New("401 unauthorized")
	}
	_, err = main.ResolveAtomicImagePinsForTest(context.Background(), dir, map[string]bool{"admin": true}, failing)
	if err == nil || !strings.Contains(err.Error(), "docker login") || !strings.Contains(err.Error(), "by digest") {
		t.Fatalf("unresolvable tag = %v, want the docker login / digest remedy", err)
	}

	// A project the CLI cannot read pins nothing; the server explains it.
	empty := t.TempDir()
	if err := os.WriteFile(filepath.Join(empty, "compose.yaml"), []byte("services: ["), 0o600); err != nil {
		t.Fatal(err)
	}
	if pins, err := main.ResolveAtomicImagePinsForTest(context.Background(), empty, nil, failing); err != nil || len(pins) != 0 {
		t.Fatalf("unreadable project = %v %v, want no pins and no error", pins, err)
	}
}
