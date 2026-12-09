package mcpmanagement

import (
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// PostgresRecoveryCIBindingStatus describes a bridge-local authorization for an exact recovery.
type PostgresRecoveryCIBindingStatus struct {
	SchemaVersion     int                           `json:"schema_version"`
	BindingID         string                        `json:"binding_id"`
	Audience          string                        `json:"audience"`
	ExpiresAt         time.Time                     `json:"expires_at"`
	RevokedAt         *time.Time                    `json:"revoked_at,omitempty"`
	Status            string                        `json:"status"`
	Code              string                        `json:"code"`
	NextStep          string                        `json:"next_step"`
	GitHub            api.HostingOIDCTrustRules     `json:"github"`
	ReviewedCommitSHA string                        `json:"reviewed_commit_sha"`
	Project           string                        `json:"project,omitempty"`
	ReleaseRecord     *recoveryHandoffReleaseRecord `json:"release_record,omitempty"`
	OperationID       string                        `json:"operation_id"`
}

const (
	PostgresRecoveryCIBindingActive             = "active"
	PostgresRecoveryCIBindingExpired            = "expired"
	PostgresRecoveryCIBindingAuthorizationEnded = "authorization_ended"
	PostgresRecoveryCIBindingRevoked            = "revoked"
)

// PostgresRecoveryCIBindingDecision returns the stable code and guidance for a binding state.
func PostgresRecoveryCIBindingDecision(state string) (code, next string) {
	switch state {
	case PostgresRecoveryCIBindingRevoked:
		return "recovery_oidc_binding_revoked", "Register a new binding after reviewing the workflow and release record."
	case PostgresRecoveryCIBindingExpired:
		return "recovery_oidc_binding_expired", "Check the original promotion plan and OAuth lease, then register a fresh binding."
	case PostgresRecoveryCIBindingAuthorizationEnded:
		return "recovery_oidc_authorization_ended", "Use the current OAuth token for the connection that owns the promotion plan to register a fresh binding."
	case PostgresRecoveryCIBindingActive:
		return "recovery_oidc_binding_active", "Run the approved workflow with this binding ID and the saved release record."
	default:
		return "", ""
	}
}
