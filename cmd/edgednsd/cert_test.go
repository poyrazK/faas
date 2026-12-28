// adr: 20261103163954
package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/edgecert"
	"github.com/onebox-faas/faas/pkg/edgedns"
)

// The manager reads its account key and recipient from the credential
// files and orders nothing until it runs.
func TestNewCertManagerReadsItsCredentials(t *testing.T) {
	dir := t.TempDir()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, _ := x509.MarshalECPrivateKey(key)
	keyFile := filepath.Join(dir, "acme_account_key")
	if err := os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der}), 0o400); err != nil {
		t.Fatal(err)
	}
	id, _ := agekey.GenerateClassicIdentity()
	recipientFile := filepath.Join(dir, "edge_tls_recipient")
	if err := os.WriteFile(recipientFile, []byte(id.Recipient().String()+"\n"), 0o444); err != nil {
		t.Fatal(err)
	}
	dns, _ := edgedns.NewCloudflare("http://127.0.0.1:0", "tok")
	c := certConfig{names: []string{"*.gregale.dev"}, zoneID: "zone-1", ca: edgecert.CALetsEncryptStaging, accountKeyFile: keyFile, recipientFile: recipientFile}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	m, err := certManagerFor(c, dns, log)
	if err != nil {
		t.Fatal(err)
	}
	if m.Recipient.String() != id.Recipient().String() || m.Orderer.CA() != edgecert.CALetsEncryptStaging {
		t.Fatalf("manager = %+v", m)
	}
	c.accountKeyFile = recipientFile
	if _, err := certManagerFor(c, dns, log); err == nil || !strings.Contains(err.Error(), "ACME account key") {
		t.Fatalf("a recipient as the account key: err = %v", err)
	}
}

// The watch reads Cert Spotter with the API key from its credential file,
// when there is one.
func TestNewTransparencyReadsItsKey(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	c := watchConfig{domain: "gregale.dev", allow: []string{"*.gregale.dev"}}
	w, err := newTransparency(c, nil, nil, log)
	if err != nil || w.Domain != "gregale.dev" || w.Source.(*edgecert.CertSpotter).Key != "" {
		t.Fatalf("no key: %+v, %v", w, err)
	}
	c.apiKeyFile = filepath.Join(t.TempDir(), "certspotter_api_key")
	if _, err := newTransparency(c, nil, nil, log); err == nil || !strings.Contains(err.Error(), "Cert Spotter API key") {
		t.Fatalf("a missing key file: err = %v", err)
	}
	if err := os.WriteFile(c.apiKeyFile, []byte("k-123\n"), 0o400); err != nil {
		t.Fatal(err)
	}
	if w, err = newTransparency(c, nil, nil, log); err != nil || w.Source.(*edgecert.CertSpotter).Key != "k-123" {
		t.Fatalf("key: %+v, %v", w, err)
	}
}

func certManagerFor(c certConfig, dns *edgedns.Cloudflare, log *slog.Logger) (*edgecert.Manager, error) {
	orderer, err := newOrderer(c, dns, log)
	if err != nil {
		return nil, err
	}
	return newCertManager(c, orderer, nil, nil, log)
}

// Preview certificates are off without a recipient, and need the challenge
// zone and the apps domains' certificate settings with one.
func TestPreviewConfig(t *testing.T) {
	env := map[string]string{"FAAS_SANDBOX_PREVIEW_CHALLENGE_ZONE": "ACME.gregale.dev."}
	get := func(k string) string { return env[k] }
	if c, err := previewConfigFromEnv(get, true); err != nil || c.enabled() {
		t.Fatalf("without a recipient = %+v, %v", c, err)
	}
	env["FAAS_EDGEDNS_PREVIEW_CERT_RECIPIENT_FILE"] = "/run/r"
	if c, err := previewConfigFromEnv(get, true); err != nil || !c.enabled() || c.challengeZone != "acme.gregale.dev" {
		t.Fatalf("complete = %+v, %v", c, err)
	}
	if _, err := previewConfigFromEnv(get, false); err == nil {
		t.Fatal("accepted without the certificate settings")
	}
	delete(env, "FAAS_SANDBOX_PREVIEW_CHALLENGE_ZONE")
	if _, err := previewConfigFromEnv(get, true); err == nil {
		t.Fatal("accepted without a challenge zone")
	}
}
