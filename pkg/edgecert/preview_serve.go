package edgecert

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
)

// PreviewCertificatePath is the control-listener path Caddy's
// get_certificate http manager asks for a certificate.
const PreviewCertificatePath = "/v1/internal/tls/certificate"

// ServedPreview is one verified preview domain as the edge reads it; the
// certificate fields are empty while it has none.
type ServedPreview struct {
	Domain    string
	CA        string
	SHA256    string
	ChainPEM  string
	KeySealed []byte
}

// ServedPreviewStore lists the verified preview domains.
type ServedPreviewStore interface {
	ServedPreviews(ctx context.Context) ([]ServedPreview, error)
}

func (s *PgStore) ServedPreviews(ctx context.Context) ([]ServedPreview, error) {
	rows, err := s.q.ServedSandboxPreviewDomains(ctx, s.pool, previewPlans())
	if err != nil {
		return nil, fmt.Errorf("edgecert: read the sandbox preview domains: %w", err)
	}
	out := make([]ServedPreview, 0, len(rows))
	for _, r := range rows {
		out = append(out, ServedPreview{Domain: r.Domain, CA: r.Ca, SHA256: r.Sha256, ChainPEM: r.ChainPem, KeySealed: r.KeySealed})
	}
	return out, nil
}

// PreviewCertificates is the control-plane edge's copy of the sandbox preview
// domains' wildcard certificates (ADR-20261225220552 §5). Keys are opened
// with the preview-tls identity and kept in memory only. Caddy asks for one on
// each full handshake, so an answer never reads Postgres, and what is loaded
// keeps being served while Postgres is down.
type PreviewCertificates struct {
	Identities []*agekey.Identity
	Store      ServedPreviewStore
	Log        *slog.Logger
	// Roots verifies production chains; nil is the system roots.
	Roots *x509.CertPool

	set atomic.Pointer[map[string]previewServed]
}

type previewServed struct {
	sha256   string
	pem      []byte // the chain, then the key; nil without a certificate
	notAfter time.Time
}

// Load reads the domains and serves them in place of the current ones.
func (p *PreviewCertificates) Load(ctx context.Context) error {
	rows, err := p.Store.ServedPreviews(ctx)
	if err != nil {
		return err
	}
	current := p.current()
	next := make(map[string]previewServed, len(rows))
	for _, row := range rows {
		if have, ok := current[row.Domain]; ok && row.SHA256 != "" && have.sha256 == row.SHA256 && have.pem != nil {
			next[row.Domain] = have
			continue
		}
		if row.SHA256 == "" {
			next[row.Domain] = previewServed{}
			continue
		}
		opened, err := p.open(row)
		if err != nil {
			p.Log.Warn("edgecert: sandbox preview certificate the edge cannot serve", "domain", row.Domain, "sha256", row.SHA256, "err", err)
			// Keep an older certificate this edge could open.
			opened = current[row.Domain]
		}
		next[row.Domain] = opened
	}
	p.set.Store(&next)
	return nil
}

func (p *PreviewCertificates) current() map[string]previewServed {
	if set := p.set.Load(); set != nil {
		return *set
	}
	return nil
}

func (p *PreviewCertificates) open(row ServedPreview) (previewServed, error) {
	cert, err := openStored(Stored{ChainPEM: row.ChainPEM, KeySealed: row.KeySealed}, time.Now(), PreviewKeyNamespace, row.CA, p.Identities, p.Roots)
	if err != nil {
		return previewServed{}, err
	}
	if names := leafNames(cert.Leaf); !slices.Equal(names, []string{"*." + row.Domain}) {
		return previewServed{}, fmt.Errorf("the leaf names %v", names)
	}
	der, err := x509.MarshalPKCS8PrivateKey(cert.PrivateKey)
	if err != nil {
		return previewServed{}, fmt.Errorf("encode the key: %w", err)
	}
	defer clear(der)
	var out bytes.Buffer
	for _, c := range cert.Certificate {
		_ = pem.Encode(&out, &pem.Block{Type: "CERTIFICATE", Bytes: c})
	}
	_ = pem.Encode(&out, &pem.Block{Type: "PRIVATE KEY", Bytes: der})
	return previewServed{sha256: row.SHA256, pem: out.Bytes(), notAfter: cert.Leaf.NotAfter}, nil
}

// Covers reports whether host is one label below a verified preview domain.
func (p *PreviewCertificates) Covers(host string) bool {
	_, domain, _ := strings.Cut(host, ".")
	_, ok := p.current()[domain]
	return ok
}

// ServeHTTP answers Caddy's certificate manager: the chain and key for
// server_name, or 204, which leaves the name to on-demand TLS. The answer
// holds a private key, so only a loopback peer gets one.
func (p *PreviewCertificates) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	addr, aerr := netip.ParseAddr(host)
	if err != nil || aerr != nil || !addr.Unmap().IsLoopback() {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	name := strings.ToLower(strings.TrimSuffix(r.URL.Query().Get("server_name"), "."))
	_, domain, _ := strings.Cut(name, ".")
	served := p.current()[domain]
	if served.pem == nil || time.Now().After(served.notAfter) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set("Content-Type", "application/pem-certificate-chain")
	_, _ = w.Write(served.pem)
}

// Watch reloads on each change and every api.EdgeCertificateReloadInterval
// until ctx ends.
func (p *PreviewCertificates) Watch(ctx context.Context, pool *pgxpool.Pool) {
	notices := make(chan struct{}, 1)
	go listen(ctx, pool, PreviewNotifyChannel, p.Log, notices)
	ticker := time.NewTicker(api.EdgeCertificateReloadInterval)
	defer ticker.Stop()
	for {
		if err := p.Load(ctx); err != nil && !errors.Is(err, context.Canceled) {
			p.Log.Warn("edgecert: reload the sandbox preview certificates; keeping the served ones", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-notices:
		case <-ticker.C:
		}
	}
}
