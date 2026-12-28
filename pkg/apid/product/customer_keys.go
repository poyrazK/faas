package product

import (
	"crypto/subtle"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/productcontrol"
	"github.com/onebox-faas/faas/pkg/state"
)

// Customer API keys (ADR-20261216185411). A key is sent as
// "Authorization: Bearer gpk_…" on the routes registered with CustomerOrKey;
// every other customer route still needs a session.

func (s *Service) customerKeyStore() (state.ProductCustomerKeyStore, bool) {
	store, ok := s.Host.Store().(state.ProductCustomerKeyStore)
	return store, ok
}

func customerKeyCredential(r *http.Request) (string, bool) {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	return token, ok && strings.HasPrefix(token, api.ProductCustomerKeyPrefix)
}

func customerKeyRefused(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", `Bearer realm="product"`)
	api.WriteProblem(w, api.NewProblem(http.StatusUnauthorized, api.CodeProductKeyInvalid, "API key not accepted",
		"the key is unknown, expired, revoked or for another product; ask your workspace admin for a new key"))
}

// CustomerOrKey accepts a customer API key, or else a session as Customer does.
func (s *Service) CustomerOrKey(permission api.ProductPermission, next httpkit.AccountHandler) http.HandlerFunc {
	session := s.Customer(permission, next)
	return func(w http.ResponseWriter, r *http.Request) {
		// A tool of the MCP server, called by a member it signed in.
		if caller, ok := r.Context().Value(mcpOAuthCallerKey{}).(mcpOAuthCaller); ok {
			s.customerMCPVerified(w, r, caller, permission, next)
			return
		}
		token, ok := customerKeyCredential(r)
		if !ok {
			session(w, r)
			return
		}
		realm, err := s.customerRealm(r)
		if err != nil {
			customerError(w, err)
			return
		}
		identity, ok := s.customerKeyIdentity(w, r, realm, token)
		if !ok || !customerPermissionAllowed(w, identity.Access.Permissions, permission) || !s.customerOperationAllowed(w, r, realm, identity.TenantID) {
			return
		}
		*r = *r.WithContext(authmw.WithProductCustomer(r.Context(), realm.account, identity))
		next(w, r, realm.account)
	}
}

// customerKeyIdentity checks a key against its product, its workspace's live
// assignment and the current access policy.
func (s *Service) customerKeyIdentity(w http.ResponseWriter, r *http.Request, realm customerRealm, token string) (authmw.ProductCustomerIdentity, bool) {
	var id authmw.ProductCustomerIdentity
	store, ok := s.customerKeyStore()
	if !ok {
		customerError(w, customerAuthFailure{http.StatusServiceUnavailable})
		return id, false
	}
	now := time.Now()
	prefix, valid := productcontrol.ParseKey(token)
	rec, err := store.ProductCustomerKeyByPrefix(r.Context(), prefix, now)
	if !valid || errors.Is(err, state.ErrNotFound) || err == nil && (subtle.ConstantTimeCompare([]byte(rec.Hash), []byte(productcontrol.KeyHash(token))) != 1 ||
		rec.Key.State != api.ProductCustomerKeyActive || rec.AccountID != realm.account.ID || rec.AppID != realm.app.ID || rec.AuthAppID != realm.authApp.ID) {
		customerKeyRefused(w)
		return id, false
	}
	if err != nil {
		customerError(w, err)
		return id, false
	}
	if !s.customerKeyWorkspaceLive(w, r, realm, rec) {
		return id, false
	}
	if err := store.TouchProductCustomerKey(r.Context(), rec.Key.ID, now); err != nil {
		slog.WarnContext(r.Context(), "product customer key last use not recorded", "key_prefix", rec.Key.Prefix, "error", err)
	}
	access := api.ProductCustomerAccess{Role: rec.Key.CreatedBy.Role, PolicyRevision: realm.catalog.Revision,
		Permissions: productcontrol.KeyAccess(realm.catalog.Spec.Access, rec.Key.CreatedBy.Role, rec.Key.Permissions)}
	return authmw.ProductCustomerIdentity{TenantID: rec.Key.TenantID, OrganizationID: rec.OrganizationID, AuthApp: realm.authApp.Slug, AuthAppID: realm.authApp.ID,
		ProductSlug: realm.app.Slug, Access: access, KeyID: rec.Key.ID, KeyFeatures: rec.Key.Features}, true
}

// A key works only while its organization is still the product's customer
// for the same workspace and that workspace's tenant is active.
func (s *Service) customerKeyWorkspaceLive(w http.ResponseWriter, r *http.Request, realm customerRealm, rec state.ProductCustomerKeyRecord) bool {
	customer, err := realm.store.ProductCustomerByAuthOrganization(r.Context(), realm.account.ID, realm.app.ID, rec.OrganizationID)
	if errors.Is(err, state.ErrNotFound) || err == nil && customer.TenantID != rec.Key.TenantID {
		customerKeyRefused(w)
		return false
	}
	if err != nil {
		customerError(w, err)
		return false
	}
	tenants, ok := s.Host.Store().(state.PlatformTenantStore)
	if !ok {
		customerError(w, customerAuthFailure{http.StatusServiceUnavailable})
		return false
	}
	tenant, err := tenants.GetPlatformTenant(r.Context(), realm.account.ID, rec.Key.TenantID)
	if errors.Is(err, state.ErrNotFound) || err == nil && tenant.Status != state.PlatformTenantActive {
		customerKeyRefused(w)
		return false
	}
	if err != nil {
		customerError(w, err)
		return false
	}
	return true
}

// customerKeyFeatureAllowed refuses a start outside the calling key's
// feature list. Session calls pass.
func customerKeyFeatureAllowed(w http.ResponseWriter, r *http.Request, feature string) bool {
	id, ok := authmw.ProductCustomerFromContext(r.Context())
	if !ok || id.KeyID == "" || productcontrol.KeyAllowsFeature(id.KeyFeatures, feature) {
		return true
	}
	api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeProductKeyFeatureDenied, "Feature not allowed for this key",
		"this API key may start only the features it lists; ask your workspace admin for a key that includes "+feature))
	return false
}

type customerKeyContext struct {
	store state.ProductCustomerKeyStore
	id    authmw.ProductCustomerIdentity
	realm customerRealm
}

func (s *Service) customerKeys(w http.ResponseWriter, r *http.Request) (customerKeyContext, bool) {
	var c customerKeyContext
	var ok bool
	if c.id, ok = authmw.ProductCustomerFromContext(r.Context()); !ok || c.id.KeyID != "" {
		customerError(w, state.ErrProductAccess)
		return c, false
	}
	if c.store, ok = s.customerKeyStore(); !ok {
		customerError(w, customerAuthFailure{http.StatusServiceUnavailable})
		return c, false
	}
	realm, err := s.customerRealm(r)
	if err == nil && (realm.authApp.ID != c.id.AuthAppID || realm.authApp.Slug != c.id.AuthApp) {
		err = state.ErrProductAccess
	}
	if err != nil {
		customerError(w, err)
		return c, false
	}
	c.realm = realm
	return c, true
}

// customerKeyActor names the signed-in member for the key's record and
// audit. It asks the Auth app's own user route: every Auth app serves it,
// while the email-recipient route exists only where Product Control email is
// on. Customer already verified this session's workspace and role; as that
// route did, this one refuses a member who is anonymous or has not confirmed
// an email address.
func (s *Service) customerKeyActor(r *http.Request, c customerKeyContext) (string, error) {
	cookie, err := r.Cookie(c.realm.cookieName("access"))
	if err != nil {
		return "", customerAuthFailure{http.StatusUnauthorized}
	}
	var user struct {
		ID               string `json:"id"`
		Email            string `json:"email"`
		EmailConfirmedAt string `json:"email_confirmed_at"`
		IsAnonymous      bool   `json:"is_anonymous"`
	}
	if err = s.authCall(r.Context(), c.realm, http.MethodGet, "/auth/v1/user", cookie.Value, nil, &user); err != nil {
		return "", err
	}
	if !canonicalEmailID(user.ID) {
		return "", customerAuthFailure{http.StatusServiceUnavailable}
	}
	if user.IsAnonymous || user.Email == "" || user.EmailConfirmedAt == "" {
		return "", state.ErrProductAccess
	}
	return user.ID, nil
}

func (s *Service) CustomerKeyList(w http.ResponseWriter, r *http.Request, acct state.Account) {
	c, ok := s.customerKeys(w, r)
	if !ok {
		return
	}
	now := time.Now().UTC()
	keys, err := c.store.ListProductCustomerKeys(r.Context(), acct.ID, c.realm.app.ID, c.id.TenantID, now)
	if err != nil {
		customerError(w, err)
		return
	}
	if !c.id.Access.Permissions.ViewBilling {
		// keys:manage alone does not show what the workspace is charged.
		for i := range keys {
			if keys[i].Usage != nil {
				u := *keys[i].Usage
				u.AmountMillicents = nil
				keys[i].Usage = &u
			}
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	httpkit.WriteJSON(w, http.StatusOK, api.ProductCustomerKeyList{Keys: keys, ObservedAt: now})
}

func (s *Service) CustomerKeyCreate(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var req api.ProductCustomerKeyCreate
	if !httpkit.DecodeJSONLimit(w, r, &req, api.ProductControlKeyBodyMaxBytes) {
		return
	}
	c, ok := s.customerKeys(w, r)
	if !ok {
		return
	}
	permissions, err := productcontrol.ValidateKeyCreate(req, c.id.Access.Permissions, c.realm.catalog.Spec.Features)
	if err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	req.Permissions = permissions
	s.issueCustomerKey(w, r, c, req, "")
}

func (s *Service) CustomerKeyRotate(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var req api.ProductCustomerKeyRotate
	if r.ContentLength != 0 && !httpkit.DecodeJSONLimit(w, r, &req, api.ProductControlKeyBodyMaxBytes) {
		return
	}
	c, ok := s.customerKeys(w, r)
	if !ok {
		return
	}
	old, err := c.store.GetProductCustomerKey(r.Context(), acct.ID, c.realm.app.ID, c.id.TenantID, r.PathValue("key"), time.Now())
	if err != nil {
		customerError(w, err)
		return
	}
	next := api.ProductCustomerKeyCreate{Name: old.Key.Name, Permissions: old.Key.Permissions, Features: old.Key.Features,
		ExpiresInDays: req.ExpiresInDays, MonthlyStarts: old.Key.MonthlyStarts, MonthlyUnits: old.Key.MonthlyUnits}
	if _, err := productcontrol.ValidateKeyCreate(next, c.id.Access.Permissions, c.realm.catalog.Spec.Features); err != nil {
		api.WriteProblem(w, api.ErrValidation("this key can no longer be replaced as it is: "+err.Error()+"; create a new key instead"))
		return
	}
	s.issueCustomerKey(w, r, c, next, old.Key.ID)
}

func (s *Service) issueCustomerKey(w http.ResponseWriter, r *http.Request, c customerKeyContext, req api.ProductCustomerKeyCreate, replaces string) {
	now := time.Now().UTC().Truncate(time.Second)
	expires, err := productcontrol.KeyExpiry(req.ExpiresInDays, now)
	if err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	actor, err := s.customerKeyActor(r, c)
	if err != nil {
		customerError(w, err)
		return
	}
	token, prefix, hash, err := productcontrol.NewKey()
	if err != nil {
		customerError(w, err)
		return
	}
	key := api.ProductCustomerKey{ID: uuid.NewString(), Prefix: prefix, Name: req.Name, TenantID: c.id.TenantID, Permissions: req.Permissions, Features: req.Features,
		MonthlyStarts: req.MonthlyStarts, MonthlyUnits: req.MonthlyUnits, CreatedBy: api.ProductCustomerKeyCreator{ActorID: actor, Role: c.id.Access.Role},
		CreatedAt: now, ExpiresAt: expires, ReplacesKeyID: replaces}
	key, err = c.store.CreateProductCustomerKey(r.Context(), state.ProductCustomerKeyRecord{AccountID: c.realm.account.ID, AppID: c.realm.app.ID,
		AuthAppID: c.id.AuthAppID, OrganizationID: c.id.OrganizationID, Hash: hash, Key: key})
	if errors.Is(err, state.ErrProductKeyLimit) {
		api.WriteProblem(w, api.ErrProductKeyLimit(api.ProductControlMaxKeysPerWorkspace))
		return
	}
	if err != nil {
		customerError(w, err)
		return
	}
	event := "product.customer.key_created"
	if replaces != "" {
		event = "product.customer.key_rotated"
	}
	s.Host.EmitAudit(r.Context(), event, &c.realm.account.ID, map[string]any{"app_id": c.realm.app.ID, "tenant_id": c.id.TenantID, "key_id": key.ID,
		"key_prefix": key.Prefix, "replaces_key_id": replaces, "actor_id": actor, "permissions": key.Permissions, "expires_at": key.ExpiresAt})
	w.Header().Set("Cache-Control", "no-store")
	httpkit.WriteJSON(w, http.StatusCreated, api.ProductCustomerKeyCreated{Key: key, Secret: token})
}

func (s *Service) CustomerKeyRevoke(w http.ResponseWriter, r *http.Request, acct state.Account) {
	c, ok := s.customerKeys(w, r)
	if !ok {
		return
	}
	actor, err := s.customerKeyActor(r, c)
	if err != nil {
		customerError(w, err)
		return
	}
	s.revokeCustomerKey(w, r, c.store, acct.ID, c.realm.app.ID, c.id.TenantID, api.ProductCustomerKeyRevokedByCustomer, actor)
}

func (s *Service) revokeCustomerKey(w http.ResponseWriter, r *http.Request, store state.ProductCustomerKeyStore, account, app, tenant, by, actor string) {
	now := time.Now()
	changed, err := store.RevokeProductCustomerKey(r.Context(), account, app, tenant, r.PathValue("key"), by, now)
	if err != nil {
		customerError(w, err)
		return
	}
	rec, err := store.GetProductCustomerKey(r.Context(), account, app, tenant, r.PathValue("key"), now)
	if err != nil {
		customerError(w, err)
		return
	}
	if changed {
		s.Host.EmitAudit(r.Context(), "product.customer.key_revoked", &account, map[string]any{"app_id": app, "tenant_id": tenant, "key_id": rec.Key.ID,
			"key_prefix": rec.Key.Prefix, "revoked_by": by, "actor_id": actor})
	}
	httpkit.WriteJSON(w, http.StatusOK, rec.Key)
}

// OwnerCustomerKeys lists a customer workspace's keys for the product owner.
func (s *Service) OwnerCustomerKeys(w http.ResponseWriter, r *http.Request, acct state.Account) {
	_, app, ok := s.owned(w, r, acct)
	if !ok {
		return
	}
	store, ok := s.customerKeyStore()
	if !ok {
		respond(w, nil, state.ErrProductBindingUnavailable)
		return
	}
	now := time.Now().UTC()
	keys, err := store.ListProductCustomerKeys(r.Context(), acct.ID, app.ID, r.PathValue("tenant"), now)
	respond(w, api.ProductCustomerKeyList{Keys: keys, ObservedAt: now}, err)
}

// OwnerRevokeCustomerKey revokes a customer's key at once.
func (s *Service) OwnerRevokeCustomerKey(w http.ResponseWriter, r *http.Request, acct state.Account) {
	_, app, ok := s.owned(w, r, acct)
	if !ok {
		return
	}
	store, ok := s.customerKeyStore()
	if !ok {
		respond(w, nil, state.ErrProductBindingUnavailable)
		return
	}
	s.revokeCustomerKey(w, r, store, acct.ID, app.ID, r.PathValue("tenant"), api.ProductCustomerKeyRevokedByOwner, "")
}
