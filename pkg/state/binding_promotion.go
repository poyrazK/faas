// adr: 429 — a promotion compares binding facts at the traffic write boundary.
package state

import (
	"context"
	"errors"
	"time"
)

var (
	ErrBindingPromotionChanged = errors.New("binding promotion observations changed")
	ErrBindingPromotionExpired = errors.New("binding promotion evidence expired")
	ErrPreparedCachePromotion  = errors.New("prepared cache cannot be published for this promotion")
)

// These tokens are internal and cannot be supplied by a public API caller.
type BindingPromotionFence struct {
	PreparedCache             *PreparedCacheFence `json:"-"`
	UseRegularCacheRefresh    bool                `json:"-"`
	AccountID                 string              `json:"account_id"`
	AppID                     string              `json:"app_id"`
	DeploymentID              string              `json:"deployment_id"`
	Scope                     string              `json:"scope"`
	Revision                  string              `json:"revision"`
	ValidUntil                time.Time           `json:"valid_until"`
	PolicyRevision            int64               `json:"policy_revision"`
	MaxVerificationAge        time.Duration       `json:"max_verification_age_ns"`
	AllowUnsupported          bool                `json:"allow_unsupported"`
	RequireApplicationAck     bool                `json:"require_application_ack"`
	ObjectStorageRequirements map[string]string   `json:"object_storage_requirements,omitempty"`
	QueueRequirements         map[string]string   `json:"queue_requirements,omitempty"`
}

// PreparedCacheFence pins the saved plan and the snapshot the gateway captured
// during this action. It is never decoded from a public request.
type PreparedCacheFence struct {
	StageID     string
	PlanVersion string
	ExpiresAt   time.Time
}

type BindingPromotionResult struct {
	Deployment  Deployment
	FromPercent int
	CheckedAt   time.Time
}

type BindingPromotionStore interface {
	ReadBindingPromotionRevision(context.Context, string, string) (string, error)
	BindingPromotionBackend() any
	PromoteDeploymentWithBindings(context.Context, string, BindingPromotionFence, string) (BindingPromotionResult, error)
}

type bindingTrafficGuard struct {
	fence       BindingPromotionFence
	snapshot    Deployment
	checkedAt   time.Time
	fromPercent int
}

func (g *bindingTrafficGuard) check(deployment Deployment, accountID, revision string, now time.Time) error {
	f := g.fence
	if accountID != f.AccountID || deployment.AppID != f.AppID || !sameDeploymentID(deployment.ID, f.DeploymentID) || normalizedDeploymentScope(deployment.Scope) != f.Scope ||
		deployment.RootfsKey == "" || deployment.ImageDigest == "" || f.Revision == "" || revision != f.Revision {
		return ErrBindingPromotionChanged
	}
	if !f.ValidUntil.IsZero() && now.After(f.ValidUntil) {
		return ErrBindingPromotionExpired
	}
	g.checkedAt, g.fromPercent = now.UTC(), deployment.TrafficPercent
	return nil
}
