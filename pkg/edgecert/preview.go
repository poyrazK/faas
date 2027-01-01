package edgecert

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/edgecert/certpg/sqlc"
)

// PreviewKeyNamespace tags a sandbox preview domain's sealed certificate key.
const PreviewKeyNamespace = "sandbox_preview_tls_key"

// PreviewNotifyChannel announces a change to a preview domain or its
// certificate.
const PreviewNotifyChannel = "sandbox_preview_domains"

// previewErrorMax bounds a stored order error, which the customer reads.
const previewErrorMax = 1024

// PreviewOrder is a sandbox preview domain that needs a certificate.
type PreviewOrder struct {
	DomainID  string
	AccountID string
	Domain    string
	Failures  int
}

// PreviewStore keeps sandbox preview domains' certificates; edgednsd is its
// only writer.
type PreviewStore interface {
	// ToOrder lists domains whose certificate is missing or due at now.
	ToOrder(ctx context.Context, ca, kid string, now time.Time, max int) ([]PreviewOrder, error)
	PutPreview(ctx context.Context, domainID string, c Certificate) error
	FailPreview(ctx context.Context, domainID, ca, reason string, next time.Time) error
}

// previewPlans are the plans that serve sandbox previews on their own domains.
func previewPlans() []string {
	var out []string
	for _, p := range []api.Plan{api.PlanFree, api.PlanHobby, api.PlanPro, api.PlanScale} {
		if api.SandboxPreviewDomainsMax[p.PlanIndex()] > 0 {
			out = append(out, string(p))
		}
	}
	return out
}

func (s *PgStore) ToOrder(ctx context.Context, ca, kid string, now time.Time, max int) ([]PreviewOrder, error) {
	rows, err := s.q.SandboxPreviewDomainsToOrder(ctx, s.pool, sqlc.SandboxPreviewDomainsToOrderParams{Plans: previewPlans(), Ca: ca,
		KeyKid: kid, RenewBefore: timestamp(now.Add(api.SandboxPreviewCertRenewBefore)), Now: timestamp(now), Max: int32(max)})
	if err != nil {
		return nil, fmt.Errorf("edgecert: list sandbox preview domains to order for: %w", err)
	}
	out := make([]PreviewOrder, 0, len(rows))
	for _, r := range rows {
		out = append(out, PreviewOrder{DomainID: r.ID, AccountID: r.AccountID, Domain: r.Domain, Failures: int(r.Failures)})
	}
	return out, nil
}

func (s *PgStore) PutPreview(ctx context.Context, domainID string, c Certificate) error {
	return s.changePreview(ctx, domainID, func(tx pgx.Tx) (int64, error) {
		return s.q.PutSandboxPreviewCertificate(ctx, tx, sqlc.PutSandboxPreviewCertificateParams{DomainID: domainID, Ca: c.CA, Sha256: c.SHA256,
			ChainPem: c.ChainPEM, KeySealed: c.KeySealed, KeyKid: c.KeyKID, NotBefore: timestamp(c.NotBefore), NotAfter: timestamp(c.NotAfter)})
	})
}

func (s *PgStore) FailPreview(ctx context.Context, domainID, ca, reason string, next time.Time) error {
	return s.changePreview(ctx, domainID, func(tx pgx.Tx) (int64, error) {
		return s.q.FailSandboxPreviewCertificate(ctx, tx, sqlc.FailSandboxPreviewCertificateParams{DomainID: domainID, Ca: ca, LastError: reason, NextAttemptAt: timestamp(next)})
	})
}

// changePreview runs change and announces the domain. A domain deleted
// meanwhile changes nothing.
func (s *PgStore) changePreview(ctx context.Context, domainID string, change func(pgx.Tx) (int64, error)) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		n, err := change(tx)
		if err != nil {
			return fmt.Errorf("edgecert: store the sandbox preview certificate: %w", err)
		}
		if n == 0 {
			return nil
		}
		if err := s.q.NotifySandboxPreviewDomain(ctx, tx, domainID); err != nil {
			return fmt.Errorf("edgecert: announce the sandbox preview certificate: %w", err)
		}
		return nil
	})
}

func timestamp(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t, Valid: true} }

// PreviewIssuer keeps one wildcard certificate per verified sandbox preview
// domain (ADR-20261225220552 §4). The customer's _acme-challenge record
// delegates the challenge to the domain's own name in ChallengeZone.
type PreviewIssuer struct {
	ChallengeZone string
	Recipient     *agekey.Recipient
	// CA is the CA Orderer orders from.
	CA string
	// Orderer orders for a domain whose challenge goes to challengeName.
	Orderer func(challengeName string) Orderer
	Store   PreviewStore
	Metrics *Metrics
	Log     *slog.Logger
	// Now is the clock; nil is time.Now.
	Now func() time.Time

	// started are the orders of the last hour, oldest first.
	started []startedOrder
}

type startedOrder struct {
	at      time.Time
	account string
}

// Run orders what is due every api.SandboxPreviewCertCheckInterval until ctx
// ends.
func (p *PreviewIssuer) Run(ctx context.Context) {
	ticker := time.NewTicker(api.SandboxPreviewCertCheckInterval)
	defer ticker.Stop()
	for {
		p.Step(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Step orders, one after another, the certificates due now that the hourly
// budgets allow.
func (p *PreviewIssuer) Step(ctx context.Context) {
	due, err := p.Store.ToOrder(ctx, p.CA, p.Recipient.String(), p.now(), 10*api.SandboxPreviewCertOrdersPerHour)
	if err != nil {
		if ctx.Err() == nil {
			p.Log.Warn("edgecert: sandbox preview domains", "err", err)
		}
		return
	}
	for _, d := range due {
		if ctx.Err() != nil {
			return
		}
		if p.admit(d.AccountID) {
			p.order(ctx, d)
		}
	}
}

// admit counts an order against the fleet's and the account's hourly budget.
func (p *PreviewIssuer) admit(account string) bool {
	now := p.now()
	for len(p.started) > 0 && now.Sub(p.started[0].at) >= time.Hour {
		p.started = p.started[1:]
	}
	own := 0
	for _, s := range p.started {
		if s.account == account {
			own++
		}
	}
	if len(p.started) >= api.SandboxPreviewCertOrdersPerHour || own >= api.SandboxPreviewCertAccountOrdersPerHour {
		return false
	}
	p.started = append(p.started, startedOrder{at: now, account: account})
	return true
}

func (p *PreviewIssuer) order(ctx context.Context, d PreviewOrder) {
	orderCtx, cancel := context.WithTimeout(ctx, api.EdgeCertificateOrderTimeout)
	defer cancel()
	orderer := p.Orderer(api.SandboxPreviewChallengeName(d.DomainID, p.ChallengeZone))
	cert, err := issue(orderCtx, orderer, []string{"*." + d.Domain}, p.Recipient, PreviewKeyNamespace, api.SandboxPreviewCertLifetimeMax)
	if err == nil {
		// An issued certificate is worth storing even while stopping.
		storeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		if err = p.Store.PutPreview(storeCtx, d.DomainID, cert); err == nil {
			p.Metrics.ordered(p.CA, "preview_issued")
			p.Log.Info("edgecert: sandbox preview certificate stored", "domain", d.Domain, "sha256", cert.SHA256, "not_after", cert.NotAfter)
			return
		}
	}
	if ctx.Err() != nil {
		return
	}
	p.Metrics.ordered(p.CA, "preview_failed")
	wait := min(api.SandboxPreviewCertRetryMin<<min(d.Failures, 16), api.SandboxPreviewCertRetryMax)
	p.Log.Warn("edgecert: sandbox preview certificate order failed", "domain", d.Domain, "failures", d.Failures+1, "retry_in", wait, "err", err)
	if ferr := p.Store.FailPreview(ctx, d.DomainID, p.CA, previewError(err), p.now().Add(wait)); ferr != nil {
		p.Log.Warn("edgecert: record the failed sandbox preview order", "domain", d.Domain, "err", ferr)
	}
}

// previewError is an order's error as the customer reads it.
func previewError(err error) string {
	text := strings.ToValidUTF8(strings.TrimPrefix(err.Error(), "edgecert: "), "")
	if len(text) > previewErrorMax {
		text = strings.ToValidUTF8(text[:previewErrorMax], "")
	}
	return text
}

func (p *PreviewIssuer) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}
