// adr: 20261217133700
package apidserver

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agentconnections"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) configureHostedApprovalInbox(h *agents.Handler) {
	if os.Getenv("FAAS_AGENT_APPROVAL_INBOX") != "1" || h.Access == nil || h.Inbox == nil {
		return
	}
	h.ApprovalInbox, _ = s.store.(state.HostedApprovalInboxStore)
	h.HostedApprovalActive = func(ctx context.Context, scope state.HostedApprovalScope) (bool, error) {
		return s.hostedApprovalActive(ctx, scope, h.Inbox)
	}
}

func (s *server) hostedApprovalActive(ctx context.Context, scope state.HostedApprovalScope, inbox agents.CallbackInbox) (bool, error) {
	key, err := s.store.GetAPIKey(ctx, scope.AccountID, scope.KeyID)
	if err != nil {
		return false, hostedApprovalLookupError(err)
	}
	if key.OrgID != "" && key.OrgID != scope.OrgID || (key.Status != "active" && key.Status != "grace") || key.RevokedAt != nil ||
		key.ExpiresAt != nil && !time.Now().Before(*key.ExpiresAt) || agentconnections.Kind(key) == "" ||
		!httpkit.APIKeyCarriesScope(key, api.ScopeAppsRead) || !httpkit.APIKeyCarriesScope(key, api.ScopeDeployWrite) {
		return false, nil
	}
	if reader, ok := s.store.(state.APIKeyProjectLimitReader); ok {
		if _, limited, err := reader.APIKeyProjectLimit(ctx, key.ID); err != nil || limited {
			return false, hostedApprovalLookupError(err)
		}
	}
	org, err := s.store.OrgByPersonalAccount(ctx, scope.AccountID)
	if err != nil {
		return false, hostedApprovalLookupError(err)
	}
	if org.ID != scope.OrgID || !org.Personal || org.PersonalOwnerAccountID == nil || *org.PersonalOwnerAccountID != scope.AccountID {
		return false, nil
	}
	app, err := s.store.AppByID(ctx, scope.AppID)
	if err != nil {
		return false, hostedApprovalLookupError(err)
	}
	if app.AccountID != scope.AccountID || app.OrgID != "" && app.OrgID != org.ID || app.PreviewOfSlug != "" || app.Status != state.AppActive {
		return false, nil
	}
	endpoint, err := inbox.ManagedRealtimeEndpointByID(ctx, scope.EndpointID)
	if err != nil {
		return false, hostedApprovalLookupError(err)
	}
	return endpoint.Enabled && endpoint.AppID == app.ID && endpoint.AccountID == scope.AccountID, nil
}

func hostedApprovalLookupError(err error) error {
	if errors.Is(err, state.ErrNotFound) {
		return nil
	}
	return err
}
