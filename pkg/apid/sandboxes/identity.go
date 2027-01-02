package sandboxes

// OIDC identities (ADR-20261223213000): a session created with an identity
// can mint tokens a cloud trusts, so starting one, and every call that enters
// or changes one, needs the sandboxes:identity scope besides the write
// surface. A key without it gains nothing from another key's session.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/workloadidentity"
)

// SandboxIdentityStore reads the operator's identity switch. A Store without
// it refuses identities.
type SandboxIdentityStore interface {
	SandboxIdentityEnabled(ctx context.Context) (bool, error)
}

// CanUseIdentity reports whether the caller may start and enter sessions with
// an identity.
func CanUseIdentity(r *http.Request, acct state.Account) bool {
	actor, key, ok := middleware.AccountFromContext(r)
	return ok && actor.ID == acct.ID && middleware.HasScope(r, api.ScopesSandboxesIdentitySurface...) &&
		(key == nil || key.ID != "" && key.HostingSiteID == "" && key.PlatformTenantID == "" &&
			key.AppID == "" && !key.ProjectLimited && key.OrgRole == "")
}

func identityAccessDenied() *api.Problem {
	return api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Sandbox identity access denied",
		"a sandbox with an identity requires personal account access and the sandboxes:identity scope")
}

// sessionAccess refuses a caller who may not enter sb: one linked to an app
// the caller cannot read, or one whose identity the caller may not use.
func sessionAccess(r *http.Request, acct state.Account, sb agentstore.Sandbox) *api.Problem {
	if prob := linkedAppAccess(r, acct, sb); prob != nil {
		return prob
	}
	if sb.Identity != "" && !CanUseIdentity(r, acct) {
		return identityAccessDenied()
	}
	if len(sb.Buckets) > 0 && !CanReadStorage(r, acct) {
		return bucketAccessDenied()
	}
	return nil
}

func linkedAppAccess(r *http.Request, acct state.Account, sb agentstore.Sandbox) *api.Problem {
	if sb.RequiresAppRead && !CanAccessLinkedApp(r, acct) {
		return linkedAppAccessDenied()
	}
	return nil
}

// IdentityIdempotencyKey keeps the stored responses of creates that name an
// identity, or that may answer with an open session that has one
// (get_or_create, ADR-20261224200000 §1), apart. They carry the session's token, which a key that may not
// use identities must not get by replaying one. Other creates keep the key
// they had before identities, so a retry across that release still finds its
// response instead of starting a second session.
func IdentityIdempotencyKey(r *http.Request, acct state.Account, key string) string {
	identity, bucket, open := mayAnswerRestricted(r)
	// A create that may answer with an open session may answer with one that
	// reads a bucket. Only callers who may not read storage are kept apart for
	// it, so that the others keep the key they had.
	if allowed := CanReadStorage(r, acct); bucket || open && !allowed {
		key = fmt.Sprintf("sandbox with bucket, allowed %t\n%s", allowed, key)
	}
	if !identity {
		return key
	}
	return fmt.Sprintf("sandbox with identity, allowed %t\n%s", CanUseIdentity(r, acct), key)
}

// mayAnswerRestricted reports whether a create request's body names an
// identity or asks for an open session, or cannot be read as one that does
// not; whether it names a bucket; and whether it asks for an open session. A
// body past requestMaxBytes counts as naming an identity, as it did before
// buckets. It leaves the body for the handler.
func mayAnswerRestricted(r *http.Request) (identity, bucket, open bool) {
	if r.Body == nil || r.Body == http.NoBody {
		return false, false, false
	}
	// The handler refuses a longer body, so there is no answer to store.
	raw, err := io.ReadAll(io.LimitReader(r.Body, int64(api.SandboxCreateRequestMaxBytes)+1))
	r.Body = peekedBody{Reader: io.MultiReader(bytes.NewReader(raw), r.Body), Closer: r.Body}
	var body struct {
		Identity    string `json:"identity"`
		GetOrCreate bool   `json:"get_or_create"`
		Buckets     []any  `json:"buckets"`
	}
	unread := err != nil || json.Unmarshal(raw, &body) != nil
	return unread || len(raw) > requestMaxBytes || body.GetOrCreate || body.Identity != "", len(body.Buckets) > 0, body.GetOrCreate
}

type peekedBody struct {
	io.Reader
	io.Closer
}

// identity checks a create request's identity and admits it.
func (h *Handler) identity(r *http.Request, acct state.Account, body *createBody, admission *agentstore.SandboxAdmission) *api.Problem {
	if body.Identity == "" {
		return nil
	}
	if !workloadidentity.ValidSandboxIdentity(body.Identity) {
		return api.ErrValidation("identity must be 3-40 lowercase letters, digits and hyphens, starting and ending with a letter or digit")
	}
	if !CanUseIdentity(r, acct) {
		return identityAccessDenied()
	}
	if !api.SandboxIdentity[acct.Plan.PlanIndex()] {
		return api.ErrAgentLimit(acct.Plan, "SandboxIdentity", 0, 1)
	}
	if admission.Kind != agentstore.SandboxEphemeral {
		return api.ErrSandboxUnsupported("identity", "only ephemeral sessions can have an identity")
	}
	store, ok := h.Store.(SandboxIdentityStore)
	if !ok {
		return identitiesOff()
	}
	on, err := store.SandboxIdentityEnabled(r.Context())
	if err != nil {
		return h.problem(acct, "sandbox.identity", err)
	}
	if !on {
		return identitiesOff()
	}
	admission.Identity = body.Identity
	return nil
}

func identitiesOff() *api.Problem {
	return api.ErrSandboxUnsupported("identity", "sandbox identities are not available on this platform yet")
}

// identityCopyProblem refuses copying a session with an identity: a fork,
// checkpoint or published tool of it would hold its processes' memory, tokens
// included, and anyone with the write surface may start those.
func identityCopyProblem(sb agentstore.Sandbox, what string) *api.Problem {
	if sb.Identity == "" {
		return nil
	}
	return api.ErrSandboxUnsupported("identity", "a session with an identity cannot be "+what+"; use one without")
}
