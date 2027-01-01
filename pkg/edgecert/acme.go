package edgecert

import (
	"context"
	"crypto"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/caddyserver/certmagic"
	"github.com/mholt/acmez/v3"
	"github.com/mholt/acmez/v3/acme"
	"go.uber.org/zap"

	"github.com/onebox-faas/faas/pkg/api"
)

// LetsEncrypt orders certificates from Let's Encrypt with the DNS-01
// challenge, through certmagic's DNS-01 solver and the ACME client under it
// (ADR-100's issuer stack). It drives that client directly because the
// account is ours: a fixed key the operator keeps, registered once, so
// Let's Encrypt's per-account limits and the revocation in the key-loss
// runbook always see the same account, whose URI certmagic's issuer
// neither registers for a given key nor reports. The zone publishes no CAA
// records (ADR-20261103163954 §3 as amended 2026-11-04).
type LetsEncrypt struct {
	ca      string
	client  *acmez.Client
	dns     certmagic.DNSProvider
	contact []string
	key     crypto.Signer

	mu      sync.Mutex
	account acme.Account
}

// NewLetsEncrypt returns the orderer for ca (CALetsEncrypt or
// CALetsEncryptStaging) with the account whose private key accountKeyPEM
// holds. email, when set, is the account's contact. dns publishes the
// challenges.
func NewLetsEncrypt(ca string, accountKeyPEM []byte, email string, dns certmagic.DNSProvider, log *slog.Logger) (*LetsEncrypt, error) {
	directory, err := directoryFor(ca)
	if err != nil {
		return nil, err
	}
	key, err := parseAccountKey(accountKeyPEM)
	if err != nil {
		return nil, err
	}
	if dns == nil {
		return nil, errors.New("edgecert: no DNS provider for the DNS-01 challenge")
	}
	var contact []string
	if email != "" {
		contact = []string{"mailto:" + email}
	}
	return &LetsEncrypt{
		ca:      ca,
		dns:     dns,
		contact: contact,
		key:     key,
		client: &acmez.Client{
			Client: &acme.Client{
				Directory:  directory,
				HTTPClient: &http.Client{Timeout: 30 * time.Second},
				UserAgent:  "gregale-edgednsd",
				Logger:     log,
			},
			ChallengeSolvers: dns01Solvers(dns, ""),
		},
	}, nil
}

// CA names the CA this orderer uses.
func (l *LetsEncrypt) CA() string { return l.ca }

// dns01Solvers writes DNS-01 challenges through dns, at override instead of
// _acme-challenge.<name> when it is set.
func dns01Solvers(dns certmagic.DNSProvider, override string) map[string]acmez.Solver {
	return map[string]acmez.Solver{
		acme.ChallengeTypeDNS01: &certmagic.DNS01Solver{DNSManager: certmagic.DNSManager{DNSProvider: dns, OverrideDomain: override, Logger: zap.NewNop()}},
	}
}

// Order registers the account if it is new, then orders a short-lived
// certificate (ADR-20261108100000) for names signed with key.
func (l *LetsEncrypt) Order(ctx context.Context, key crypto.Signer, names []string) ([]byte, string, error) {
	return l.order(ctx, l.client, api.EdgeCertificateProfile, key, names)
}

// order orders with client. An empty profile is the CA's default one; the
// client refuses a profile the CA's directory does not list.
func (l *LetsEncrypt) order(ctx context.Context, client *acmez.Client, profile string, key crypto.Signer, names []string) ([]byte, string, error) {
	account, err := l.Account(ctx)
	if err != nil {
		return nil, "", err
	}
	csr, err := acmez.NewCSR(key, names)
	if err != nil {
		return nil, "", fmt.Errorf("edgecert: build the CSR: %w", err)
	}
	params, err := acmez.OrderParametersFromCSR(account, csr)
	if err != nil {
		return nil, "", fmt.Errorf("edgecert: build the order: %w", err)
	}
	params.Profile = profile
	certs, err := client.ObtainCertificate(ctx, params)
	if err != nil {
		return nil, "", err
	}
	if len(certs) == 0 || len(certs[0].ChainPEM) == 0 {
		return nil, "", errors.New("edgecert: the CA returned no certificate")
	}
	return certs[0].ChainPEM, account.Location, nil
}

// Delegated orders through the same account for names whose _acme-challenge
// record is a CNAME to challengeName, which is in the solver's own zone
// (ADR-20261225220552 §4). It uses the CA's default profile.
func (l *LetsEncrypt) Delegated(challengeName string) Orderer {
	return delegated{l: l, client: &acmez.Client{Client: l.client.Client, ChallengeSolvers: dns01Solvers(l.dns, challengeName)}}
}

type delegated struct {
	l      *LetsEncrypt
	client *acmez.Client
}

func (d delegated) CA() string { return d.l.ca }

func (d delegated) Order(ctx context.Context, key crypto.Signer, names []string) ([]byte, string, error) {
	return d.l.order(ctx, d.client, "", key, names)
}

// Account returns the ACME account, registering it on first use. Posting a
// known key to newAccount returns the existing account (RFC 8555 §7.3.1), so
// a restart finds the same account and URI.
func (l *LetsEncrypt) Account(ctx context.Context) (acme.Account, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.account.Location != "" {
		return l.account, nil
	}
	account, err := l.client.NewAccount(ctx, acme.Account{Contact: l.contact, TermsOfServiceAgreed: true, PrivateKey: l.key})
	if err != nil {
		return acme.Account{}, fmt.Errorf("edgecert: register the ACME account: %w", err)
	}
	if account.Location == "" {
		return acme.Account{}, errors.New("edgecert: the CA returned no account URI")
	}
	l.account = account
	return account, nil
}

func directoryFor(ca string) (string, error) {
	switch ca {
	case CALetsEncrypt:
		return certmagic.LetsEncryptProductionCA, nil
	case CALetsEncryptStaging:
		return certmagic.LetsEncryptStagingCA, nil
	}
	return "", fmt.Errorf("edgecert: unknown CA %q (want %s or %s)", ca, CALetsEncrypt, CALetsEncryptStaging)
}

// parseAccountKey reads the account's ECDSA or Ed25519 private key, PKCS #8
// or SEC 1.
func parseAccountKey(data []byte) (crypto.Signer, error) {
	block, _ := pem.Decode(data)
	if block == nil {
		return nil, errors.New("edgecert: the ACME account key is not PEM")
	}
	if key, err := x509.ParseECPrivateKey(block.Bytes); err == nil {
		return key, nil
	}
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("edgecert: parse the ACME account key: %w", err)
	}
	signer, ok := key.(crypto.Signer)
	if !ok {
		return nil, errors.New("edgecert: the ACME account key cannot sign")
	}
	return signer, nil
}
