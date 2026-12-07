package object

// ADR-20261207225454: derive rules render a missing object of a public
// bucket through its app. apid stores the rules; gatewayd-public renders.

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
)

// maxObjectDeriveBodyBytes bounds a rules request: 20 rules of a few KiB.
const maxObjectDeriveBodyBytes = 128 << 10

// maxObjectDerivePurgeKeys bounds one purge call; the result says when more
// remain.
const maxObjectDerivePurgeKeys = 1000

func (s *Service) deriveRuleStore(w http.ResponseWriter, r *http.Request, acct state.Account) (state.App, state.ObjectBucket, state.ObjectDeriveRuleStore, bool) {
	app, st, ok := s.bucketStore(w, r, acct)
	if !ok {
		return app, state.ObjectBucket{}, nil, false
	}
	id := r.PathValue("bucket")
	if _, err := uuid.Parse(id); err != nil {
		BucketProblem(w, state.ErrNotFound)
		return app, state.ObjectBucket{}, nil, false
	}
	b, err := st.GetObjectBucket(r.Context(), acct.ID, app.ID, id)
	if err != nil {
		BucketProblem(w, err)
		return app, b, nil, false
	}
	if !s.AuthorizeBucketData(w, r, b, state.ObjectBucketPermissionWrite) {
		return app, b, nil, false
	}
	rules, ok := s.Host.Store().(state.ObjectDeriveRuleStore)
	if !ok {
		BucketProblem(w, objectstorage.ErrUnsupported)
		return app, b, nil, false
	}
	w.Header().Set("Cache-Control", "no-store")
	return app, b, rules, true
}

func deriveRulesView(bucketID string, rules []state.ObjectDeriveRule) api.ObjectDeriveRules {
	out := api.ObjectDeriveRules{BucketID: bucketID, Rules: make([]api.ObjectDeriveRule, 0, len(rules))}
	for _, r := range rules {
		out.Rules = append(out.Rules, r.API())
	}
	return out
}

// deriveProblem refuses rules before the capability is released to the
// account, and on Free: a render runs app code, like triggers.
func (s *Service) deriveProblem(acct state.Account, app state.App) *api.Problem {
	host, ok := s.Host.(CapabilityHost)
	if !ok || !host.CapabilityEnabledFor(api.ObjectStorageDeriveCapability, acct, app) {
		return api.NewProblem(http.StatusForbidden, "object_storage_derive_unavailable", "Derived objects are not available",
			"derive rules are in preview and not available to this account yet; ask support to enable them")
	}
	if !acct.Plan.TriggersAllowed() {
		return api.ErrPlanTriggersNotAllowed(acct.Plan)
	}
	return nil
}

// ListObjectDeriveRules handles GET /v1/apps/{slug}/buckets/{bucket}/derive-rules.
func (s *Service) ListObjectDeriveRules(w http.ResponseWriter, r *http.Request, acct state.Account) {
	_, b, st, ok := s.deriveRuleStore(w, r, acct)
	if !ok {
		return
	}
	rules, err := st.ListObjectDeriveRules(r.Context(), b.AccountID, b.AppID, b.ID)
	if err != nil {
		BucketProblem(w, err)
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, deriveRulesView(b.ID, rules))
}

// PutObjectDeriveRules handles PUT /v1/apps/{slug}/buckets/{bucket}/derive-rules:
// it replaces the rules one owner (api or manifest) set on the bucket and
// keeps the other owner's.
func (s *Service) PutObjectDeriveRules(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, b, st, ok := s.deriveRuleStore(w, r, acct)
	if !ok {
		return
	}
	var in api.ObjectDeriveRulesRequest
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxObjectDeriveBodyBytes))
	d.DisallowUnknownFields()
	var extra any
	if d.Decode(&in) != nil || in.Rules == nil || d.Decode(&extra) != io.EOF {
		api.WriteProblem(w, api.ErrValidation(`body must be {"rules": [...], "managed_by": "api"|"manifest"}`))
		return
	}
	owner := in.ManagedBy
	if owner == "" {
		owner = api.ObjectDeriveManagedByAPI
	}
	if owner != api.ObjectDeriveManagedByAPI && owner != api.ObjectDeriveManagedByManifest {
		api.WriteProblem(w, api.ErrValidation("managed_by must be api or manifest"))
		return
	}
	out, prob, err := s.applyDeriveRules(r.Context(), acct, app, b, st, owner, in.Rules)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if err != nil {
		BucketProblem(w, err)
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, deriveRulesView(b.ID, out))
}

// applyDeriveRules validates and stores the rules owner sets on a bucket,
// for the API and for a server-side gregale.yaml apply.
func (s *Service) applyDeriveRules(ctx context.Context, acct state.Account, app state.App, b state.ObjectBucket, st state.ObjectDeriveRuleStore, owner string, in []api.ObjectDeriveRule) ([]state.ObjectDeriveRule, *api.Problem, error) {
	if err := api.ValidateObjectDeriveRules(in); err != nil {
		return nil, api.ErrValidation(err.Error()), nil
	}
	if len(in) > 0 {
		if prob := s.deriveProblem(acct, app); prob != nil {
			return nil, prob, nil
		}
		if !objectstorage.PublicServed(b) {
			return nil, api.NewProblem(http.StatusConflict, "object_derive_requires_public_bucket", "Bucket is not public",
				"derive rules render objects served from a public bucket's mount; create the bucket with --public --serve-at"), nil
		}
	}
	current, err := st.ListObjectDeriveRules(ctx, b.AccountID, b.AppID, b.ID)
	if err != nil {
		return nil, nil, err
	}
	ids := map[string]string{}
	for _, c := range current {
		if c.ManagedBy == owner {
			ids[c.Name] = c.ID
		}
	}
	rules := make([]state.ObjectDeriveRule, 0, len(in))
	for _, r := range in {
		id := ids[r.Name]
		if id == "" {
			id = uuid.NewString()
		}
		rules = append(rules, state.ObjectDeriveRule{ID: id, Name: r.Name, Pattern: r.Pattern, Route: r.Route, Source: r.Source,
			Values: r.Values, MaxBytes: r.EffectiveMaxBytes(), Enabled: r.IsEnabled()})
	}
	out, err := st.ReplaceObjectDeriveRules(ctx, b.AccountID, b.AppID, b.ID, owner, rules)
	switch {
	case errors.Is(err, state.ErrObjectDeriveRuleClash):
		other := api.ObjectDeriveManagedByManifest
		if owner == other {
			other = api.ObjectDeriveManagedByAPI
		}
		return nil, api.NewProblem(http.StatusConflict, "object_derive_rule_owned", "Rule name in use",
			"a rule with this name was set by "+other+"; rename the rule or delete the other one first"), nil
	case errors.Is(err, state.ErrConflict):
		return nil, api.NewProblem(http.StatusConflict, "object_derive_rule_limit", "Too many derive rules",
			"a bucket holds at most 20 derive rules across the API and the manifest"), nil
	case err != nil:
		return nil, nil, err
	}
	s.Host.EmitAudit(ctx, "object_storage.derive_rules_changed", &acct.ID, map[string]any{"bucket_id": b.ID, "managed_by": owner, "rules": len(rules)})
	return out, nil, nil
}

// ensureManifestDeriveRules applies a gregale.yaml bucket entry's derive list.
func (s *Service) ensureManifestDeriveRules(ctx context.Context, acct state.Account, app state.App, b state.ObjectBucket, rules []api.ObjectDeriveRule) (*api.Problem, error) {
	st, ok := s.Host.Store().(state.ObjectDeriveRuleStore)
	if !ok {
		return nil, objectstorage.ErrUnsupported
	}
	_, prob, err := s.applyDeriveRules(ctx, acct, app, b, st, api.ObjectDeriveManagedByManifest, rules)
	return prob, err
}

// DeleteObjectDeriveRule handles DELETE /v1/apps/{slug}/buckets/{bucket}/derive-rules/{rule}.
// The objects the rule rendered stay.
func (s *Service) DeleteObjectDeriveRule(w http.ResponseWriter, r *http.Request, acct state.Account) {
	_, b, st, ok := s.deriveRuleStore(w, r, acct)
	if !ok {
		return
	}
	name := r.PathValue("rule")
	if err := st.DeleteObjectDeriveRule(r.Context(), b.AccountID, b.AppID, b.ID, name); err != nil {
		BucketProblem(w, err)
		return
	}
	s.Host.EmitAudit(r.Context(), "object_storage.derive_rule_deleted", &acct.ID, map[string]any{"bucket_id": b.ID, "rule": name})
	w.WriteHeader(http.StatusNoContent)
}

// PurgeObjectDeriveRule handles POST /v1/apps/{slug}/buckets/{bucket}/derive-rules/{rule}/purge:
// it deletes the objects the rule's renders stored, found from their write
// receipts, optionally only those rendered from one source.
func (s *Service) PurgeObjectDeriveRule(w http.ResponseWriter, r *http.Request, acct state.Account) {
	_, b, st, ok := s.deriveRuleStore(w, r, acct)
	if !ok {
		return
	}
	var in api.ObjectDerivePurgeRequest
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxObjectDeriveBodyBytes))
	d.DisallowUnknownFields()
	if err := d.Decode(&in); err != nil && !errors.Is(err, io.EOF) {
		api.WriteProblem(w, api.ErrValidation(`body must be {"source": "...", "dry_run": true|false}`))
		return
	}
	name := r.PathValue("rule")
	rules, err := st.ListObjectDeriveRules(r.Context(), b.AccountID, b.AppID, b.ID)
	if err != nil {
		BucketProblem(w, err)
		return
	}
	var rule *state.ObjectDeriveRule
	for i := range rules {
		if rules[i].Name == name {
			rule = &rules[i]
		}
	}
	if rule == nil {
		BucketProblem(w, state.ErrNotFound)
		return
	}
	receipts, ok := s.Host.Store().(state.ObjectDeriveReceiptReader)
	if !ok {
		BucketProblem(w, objectstorage.ErrUnsupported)
		return
	}
	keys, err := receipts.ListObjectDeriveReceiptKeys(r.Context(), b.AccountID, b.ID, state.ObjectDeriveSubject(rule.ID), maxObjectDerivePurgeKeys+1)
	if err != nil {
		BucketProblem(w, err)
		return
	}
	out := api.ObjectDerivePurgeResult{Rule: name, Keys: []string{}, DryRun: in.DryRun}
	if len(keys) > maxObjectDerivePurgeKeys {
		keys, out.Truncated = keys[:maxObjectDerivePurgeKeys], true
	}
	pattern, err := api.CompileObjectDerivePattern(rule.Pattern)
	if err != nil {
		BucketProblem(w, objectstorage.ErrInvalid)
		return
	}
	for _, key := range keys {
		if in.Source != "" {
			values, ok := pattern.Match(key)
			if !ok || rule.Source == "" {
				continue
			}
			source, err := api.ExpandObjectDeriveTemplate(rule.Source, values)
			if err != nil || source != in.Source {
				continue
			}
		}
		out.Keys = append(out.Keys, key)
	}
	if !in.DryRun && len(out.Keys) > 0 {
		if b.State != "ready" || s.Host.ObjectStorage() == nil {
			BucketProblem(w, state.ErrConflict)
			return
		}
		backend, err := s.Host.ObjectStorage().Resolve(b.BackendID, b.BackendFingerprint)
		if err != nil {
			BucketProblem(w, err)
			return
		}
		provider := backend.Provider
		for _, key := range out.Keys {
			if _, err := s.DeleteMutableBucketObject(r.Context(), b, provider, key, "", uuid.NewString()); err != nil && !errors.Is(err, state.ErrNotFound) && !errors.Is(err, objectstorage.ErrNotFound) {
				s.Host.EmitAudit(r.Context(), "object_storage.derive_purged", &acct.ID, map[string]any{"bucket_id": b.ID, "rule": name, "deleted": out.Deleted, "failed": true})
				BucketProblem(w, err)
				return
			}
			out.Deleted++
		}
		s.Host.EmitAudit(r.Context(), "object_storage.derive_purged", &acct.ID, map[string]any{"bucket_id": b.ID, "rule": name, "deleted": out.Deleted})
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}
