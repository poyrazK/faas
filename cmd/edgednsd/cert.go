package main

import (
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/edgecert"
	"github.com/onebox-faas/faas/pkg/edgedns"
	"github.com/onebox-faas/faas/pkg/secretbox"
)

// newOrderer builds the ACME client from c: its account key comes from a
// credential file, and the DNS-01 challenges go through dns into c's zone.
func newOrderer(c certConfig, dns *edgedns.Cloudflare, log *slog.Logger) (*edgecert.LetsEncrypt, error) {
	accountKey, err := os.ReadFile(c.accountKeyFile)
	if err != nil {
		return nil, fmt.Errorf("edgednsd: read the ACME account key: %w", err)
	}
	defer clear(accountKey)
	challenges, err := dns.DNS01(c.zoneID)
	if err != nil {
		return nil, fmt.Errorf("edgednsd: %w", err)
	}
	orderer, err := edgecert.NewLetsEncrypt(c.ca, accountKey, c.email, challenges, log.With("component", "acme"))
	if err != nil {
		return nil, fmt.Errorf("edgednsd: %w", err)
	}
	return orderer, nil
}

// newCertManager builds the certificate's manager from c, sealing to the
// edge-tls recipient in its credential file.
func newCertManager(c certConfig, orderer edgecert.Orderer, store edgecert.Store, metrics *edgecert.Metrics, log *slog.Logger) (*edgecert.Manager, error) {
	recipient, err := secretbox.LoadRecipient(c.recipientFile)
	if err != nil {
		return nil, fmt.Errorf("edgednsd: the edge-tls recipient: %w", err)
	}
	return &edgecert.Manager{
		Names:     c.names,
		Recipient: recipient,
		Orderer:   orderer,
		Store:     store,
		Metrics:   metrics,
		Log:       log,
	}, nil
}

// newPreviewIssuer builds the sandbox preview domains' issuer, which orders
// through orderer's account and seals to the preview-tls recipient.
func newPreviewIssuer(c previewConfig, orderer *edgecert.LetsEncrypt, store edgecert.PreviewStore, metrics *edgecert.Metrics, log *slog.Logger) (*edgecert.PreviewIssuer, error) {
	recipient, err := secretbox.LoadRecipient(c.recipientFile)
	if err != nil {
		return nil, fmt.Errorf("edgednsd: the preview-tls recipient: %w", err)
	}
	return &edgecert.PreviewIssuer{ChallengeZone: c.challengeZone, Recipient: recipient, CA: orderer.CA(), Orderer: orderer.Delegated,
		Store: store, Metrics: metrics, Log: log}, nil
}

// newTransparency builds the Certificate Transparency watch from c: it reads
// Cert Spotter, with the API key from its credential file when there is one,
// and tells edgednsd's certificates by the keys in store.
func newTransparency(c watchConfig, keys edgecert.KeyStore, metrics *edgecert.TransparencyMetrics, log *slog.Logger) (*edgecert.Transparency, error) {
	source := &edgecert.CertSpotter{Client: &http.Client{Timeout: api.EdgeCertificateTransparencyTimeout}}
	if c.apiKeyFile != "" {
		key, err := os.ReadFile(c.apiKeyFile)
		if err != nil {
			return nil, fmt.Errorf("edgednsd: read the Cert Spotter API key: %w", err)
		}
		source.Key = strings.TrimSpace(string(key))
	}
	return &edgecert.Transparency{
		Domain:  c.domain,
		Allow:   c.allow,
		Source:  source,
		Keys:    keys,
		Metrics: metrics,
		Log:     log,
	}, nil
}
