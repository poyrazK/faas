package apidserver

import (
	"context"
	"net/http"
	"strings"

	"filippo.io/age"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	"github.com/onebox-faas/faas/pkg/sandboxtoken"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// configureSandboxes wires ADR-20261027090013's sandbox session intents.
// Their routes belong to the agents capability, like the agent API. The
// token key derives from the session key, which every apid replica shares;
// the data plane (rollout step 4) verifies the same tokens.
func (s *server) configureSandboxes(pool *pgxpool.Pool, getenv func(string) string) error {
	// ADR-20261027090013 §11: preview URLs are off until the operator
	// names a preview domain.
	domain, err := api.NormalizeSandboxPreviewDomain(getenv("FAAS_SANDBOX_PREVIEW_DOMAIN"))
	if err != nil {
		return err
	}
	h := &sandboxes.Handler{
		PreviewDomain: domain,
		// ADR-20261112121456 §6: web egress is on only where the operator
		// says the fleet routes tenant egress through its gateway.
		WebNetwork: strings.TrimSpace(getenv("FAAS_SANDBOX_WEB_NETWORK")) == "1",
		// ADR-20261027090013 step 14: the code interpreter is on once the
		// operator names its published image.
		CodeInterpreterImage: strings.TrimSpace(getenv("FAAS_SANDBOX_CODE_INTERPRETER_IMAGE")),
		// ADR-20261122132055: persistent sessions are on once agentd,
		// schedd and vmmd pause and resume them.
		Persistent: strings.TrimSpace(getenv("FAAS_SANDBOX_PERSISTENT")) == "1",
		// ADR-20261116182615 rollout: browser sessions are on once vmmd,
		// schedd and agentd carry them.
		Browser: strings.TrimSpace(getenv("FAAS_SANDBOX_BROWSER")) == "1",
		// ADR-20261117091026 rollout: domain policies are on once vmmd,
		// schedd and agentd enforce them.
		EgressPolicy: strings.TrimSpace(getenv("FAAS_SANDBOX_EGRESS_POLICY")) == "1",
		// ADR-20261129120000 §2: git sources are on once agentd fetches
		// them.
		Source: strings.TrimSpace(getenv("FAAS_SANDBOX_SOURCE")) == "1",
		Audit: func(ctx context.Context, action, accountID string, fields map[string]any) {
			s.audit.Emit(ctx, action, &accountID, fields)
		},
		Log: s.log,
	}
	if pool != nil {
		h.Store = agentstore.New(pool)
	}
	// ADR-20261129120000 §1: secrets are on once agentd, vmmd, secretd and
	// guest-init deliver them.
	if strings.TrimSpace(getenv("FAAS_SANDBOX_SECRETS")) == "1" {
		h.SealSecrets = sealSandboxSecrets
	}
	h.EnsureImage = s.ensureSessionImage
	h.TemplateApps = s.sandboxTemplateApps()
	if s.sessions != nil {
		// Ed25519, derived from apid's session key: gateways verify with
		// the public key from Auth.SandboxTokenKeys and cannot mint.
		if issuer, err := sandboxtoken.NewIssuer(s.sessions.BindingKey()); err == nil {
			h.Tokens = issuer
		} else {
			s.log.Warn("sandbox tokens disabled", "err", err)
		}
	}
	s.sandboxAPI = h
	// ADR-20261116182615 §4: gregale_browse admits its tasks as browser
	// sessions, under the same switches and plan limits.
	if s.agentAPI != nil && h.Store != nil {
		s.agentAPI.Browse = h.AdmitBrowse
		// ADR-20261117065818 §3: gregale_browser opens its sessions the
		// same way.
		s.agentAPI.BrowserOpen = h.AdmitBrowserSession
	}
	return nil
}

// sandboxRoute serves a sandbox route, or capacity_unavailable on an apid
// configured without them.
func (s *server) sandboxRoute(next func(*sandboxes.Handler, http.ResponseWriter, *http.Request, state.Account)) accountHandler {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		if s.sandboxAPI == nil {
			api.WriteProblem(w, api.ErrCapacity("sandbox sessions are unavailable on this control-plane host"))
			return
		}
		next(s.sandboxAPI, w, r, acct)
	}
}

// sealSandboxSecrets seals a session's secrets as one runtime envelope,
// always bound to the account: only secretd opens it, for the node the
// session is placed on (ADR-20261129120000 §1).
func sealSandboxSecrets(accountID string, secrets map[string]string) ([]byte, *api.Problem) {
	recipient := runtimeSecretRecipient()
	if recipient == nil {
		return nil, api.ErrCapacity("session secrets cannot be sealed on this control-plane host")
	}
	sealed, err := secretbox.SealBound([]*age.X25519Recipient{recipient}, secretbox.Binding{AccountID: accountID}, secretbox.Envelope(secrets))
	if err != nil {
		return nil, api.ErrCapacity("session secrets could not be sealed")
	}
	return sealed, nil
}
