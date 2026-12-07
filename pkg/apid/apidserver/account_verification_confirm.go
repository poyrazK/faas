package apidserver

import (
	"net"
	"net/http"

	"github.com/onebox-faas/faas/pkg/apid/emailverify"
	"github.com/onebox-faas/faas/pkg/middleware"
	"github.com/onebox-faas/faas/pkg/state"
)

// confirmEmailVerification is POST /v1/auth/verify-email/confirm
// (emailverify.Confirmer).
func (s *server) confirmEmailVerification(w http.ResponseWriter, r *http.Request, acct state.Account) {
	c := emailverify.Confirmer{
		Consume:   s.store.ConsumeEmailVerificationToken,
		LinkHosts: s.emailLinkHosts(r),
		Log:       s.log,
	}
	if peek, ok := s.store.(state.EmailVerificationPeekStore); ok {
		c.TokenAccount = peek.EmailVerificationTokenAccount
	}
	if s.audit != nil {
		c.Audit = s.audit.Emit
	}
	c.ServeHTTP(w, r, actorAccount(r, acct))
}

// emailLinkHosts are the hosts verification mails link to: the configured
// platform domain, its www host and the API host the request reached. With
// no platform domain a mail links to whichever host its request used, which
// this request cannot know, so nothing is checked.
func (s *server) emailLinkHosts(r *http.Request) []string {
	platform := s.platformHost()
	if platform == "" || platform == domainUnset {
		return nil
	}
	apiHost := r.Host
	if h, _, err := net.SplitHostPort(r.Host); err == nil {
		apiHost = h
	}
	return []string{platform, "www." + platform, apiHost}
}

// accountCredentialLimit charges the shared dashboard per-IP bucket for the
// statuses in cfg, counting only what next answers: wrapped inside the
// authentication, scope and MFA checks, their refusals never reach it.
func (s *server) accountCredentialLimit(cfg middleware.AuthLimitConfig, next accountHandler) accountHandler {
	if s.dashboardAuthLimiter == nil {
		s.dashboardAuthLimiter = middleware.NewLimiter(cfg)
	}
	limit := middleware.AuthLimitWithLimiter(cfg, s.dashboardAuthLimiter)
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		limit(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { next(w, r, acct) })).ServeHTTP(w, r)
	}
}
