package object

// ADR-20261207225454: derive rules render a missing object of a public
// bucket through its app. apid stores the rules; gatewayd-public renders.

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
)

// deriveRuleStore loads the bucket of a derive-rules route and checks the
// caller's data permission on it: read to list rules, write to change or
// purge them.
func (s *Service) deriveRuleStore(w http.ResponseWriter, r *http.Request, acct state.Account, permission string) (state.App, state.ObjectBucket, state.ObjectDeriveRuleStore, bool) {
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
	if !s.AuthorizeBucketData(w, r, b, permission) {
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
	_, b, st, ok := s.deriveRuleStore(w, r, acct, state.ObjectBucketPermissionRead)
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
	app, b, st, ok := s.deriveRuleStore(w, r, acct, state.ObjectBucketPermissionWrite)
	if !ok {
		return
	}
	var in api.ObjectDeriveRulesRequest
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, api.MaxObjectDeriveRulesBodyBytes))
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
	if len(in) > api.MaxObjectDeriveRulesPerBucket {
		return nil, api.ErrObjectDeriveRuleLimit(len(in)), nil
	}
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
	others := 0
	for _, c := range current {
		if c.ManagedBy == owner {
			ids[c.Name] = c.ID
		} else {
			others++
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
	case errors.Is(err, state.ErrObjectDeriveRuleLimit):
		return nil, api.ErrObjectDeriveRuleLimit(others + len(rules)), nil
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
	_, b, st, ok := s.deriveRuleStore(w, r, acct, state.ObjectBucketPermissionWrite)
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
// it deletes, a page at a time, the objects the rule's renders stored and
// still own, optionally only those rendered from one source.
func (s *Service) PurgeObjectDeriveRule(w http.ResponseWriter, r *http.Request, acct state.Account) {
	_, b, st, ok := s.deriveRuleStore(w, r, acct, state.ObjectBucketPermissionWrite)
	if !ok {
		return
	}
	var in api.ObjectDerivePurgeRequest
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, api.MaxObjectDeriveRulesBodyBytes))
	d.DisallowUnknownFields()
	if err := d.Decode(&in); err != nil && !errors.Is(err, io.EOF) || in.After != "" && !objectstorage.ValidKey(in.After) {
		api.WriteProblem(w, api.ErrValidation(`body must be {"source": "...", "dry_run": true|false, "after": "<next>"}`))
		return
	}
	rule, err := findDeriveRule(r.Context(), st, b, r.PathValue("rule"))
	if errors.Is(err, state.ErrNotFound) && api.ValidObjectDeriveRuleName(r.PathValue("rule")) {
		// Renders are receipted under the rule's name, so a deleted or
		// renamed rule's objects can still be purged; only --source needs
		// the rule's pattern.
		if in.Source != "" {
			api.WriteProblem(w, api.NewProblem(http.StatusConflict, "object_derive_rule_deleted", "Rule no longer exists",
				"--source needs the rule's pattern; purge the deleted rule's objects without --source"))
			return
		}
		rule, err = state.ObjectDeriveRule{Name: r.PathValue("rule")}, nil
	}
	if err != nil {
		BucketProblem(w, err)
		return
	}
	out, err := s.purgeDerived(r.Context(), acct, b, rule, in)
	if err != nil {
		BucketProblem(w, err)
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

func findDeriveRule(ctx context.Context, st state.ObjectDeriveRuleReader, b state.ObjectBucket, name string) (state.ObjectDeriveRule, error) {
	rules, err := st.ListObjectDeriveRules(ctx, b.AccountID, b.AppID, b.ID)
	if err != nil {
		return state.ObjectDeriveRule{}, err
	}
	for _, r := range rules {
		if r.Name == name {
			return r, nil
		}
	}
	return state.ObjectDeriveRule{}, state.ErrNotFound
}

// purgeDerived handles one page of a purge: the receipts the rule still owns
// after in.After, filtered to in.Source, each checked at the provider.
func (s *Service) purgeDerived(ctx context.Context, acct state.Account, b state.ObjectBucket, rule state.ObjectDeriveRule, in api.ObjectDerivePurgeRequest) (api.ObjectDerivePurgeResult, error) {
	out := api.ObjectDerivePurgeResult{Rule: rule.Name, Keys: []string{}, DryRun: in.DryRun}
	receipts, ok := s.Host.Store().(state.ObjectDeriveReceiptReader)
	if !ok {
		return out, objectstorage.ErrUnsupported
	}
	page, err := receipts.ListObjectDeriveReceipts(ctx, b.AccountID, b.ID, state.ObjectDeriveSubject(rule.Name), in.After, api.MaxObjectDerivePurgeKeys+1)
	if err != nil {
		return out, err
	}
	if len(page) > api.MaxObjectDerivePurgeKeys {
		page = page[:api.MaxObjectDerivePurgeKeys]
		out.Truncated, out.Next = true, page[len(page)-1].Key
	}
	matched, err := filterDeriveReceipts(page, rule, in.Source)
	if err != nil || len(matched) == 0 {
		return out, err
	}
	provider, err := s.purgeProvider(b)
	if err != nil {
		return out, err
	}
	for _, rc := range matched {
		outcome, err := s.purgeDerivedKey(ctx, b, provider, rc, in.DryRun)
		if err != nil {
			s.auditDerivePurge(ctx, acct, b, rule, out, true)
			return out, err
		}
		switch outcome {
		case derivePurgeOwned:
			out.Keys = append(out.Keys, rc.Key)
			if !in.DryRun {
				out.Deleted++
			}
		case derivePurgeChanged:
			out.Skipped++
		}
	}
	if !in.DryRun {
		s.auditDerivePurge(ctx, acct, b, rule, out, false)
	}
	return out, nil
}

func (s *Service) auditDerivePurge(ctx context.Context, acct state.Account, b state.ObjectBucket, rule state.ObjectDeriveRule, out api.ObjectDerivePurgeResult, failed bool) {
	details := map[string]any{"bucket_id": b.ID, "rule": rule.Name, "deleted": out.Deleted, "skipped": out.Skipped}
	if failed {
		details["failed"] = true
	}
	s.Host.EmitAudit(ctx, "object_storage.derive_purged", &acct.ID, details)
}

// filterDeriveReceipts keeps the receipts rendered from source, or all of
// them when source is empty.
func filterDeriveReceipts(page []state.ObjectDeriveReceipt, rule state.ObjectDeriveRule, source string) ([]state.ObjectDeriveReceipt, error) {
	if source == "" {
		return page, nil
	}
	if rule.Source == "" {
		return nil, nil
	}
	pattern, err := api.CompileObjectDerivePattern(rule.Pattern)
	if err != nil {
		return nil, objectstorage.ErrInvalid
	}
	out := make([]state.ObjectDeriveReceipt, 0, len(page))
	for _, rc := range page {
		values, ok := pattern.Match(rc.Key)
		if !ok {
			continue
		}
		if got, err := api.ExpandObjectDeriveTemplate(rule.Source, values); err == nil && got == source {
			out = append(out, rc)
		}
	}
	return out, nil
}

func (s *Service) purgeProvider(b state.ObjectBucket) (objectstorage.Provider, error) {
	if b.State != "ready" || s.Host.ObjectStorage() == nil {
		return nil, state.ErrConflict
	}
	backend, err := s.Host.ObjectStorage().Resolve(b.BackendID, b.BackendFingerprint)
	if err != nil {
		return nil, err
	}
	return backend.Provider, nil
}

type derivePurgeOutcome int

const (
	derivePurgeOwned   derivePurgeOutcome = iota // the render's object: deleted (or would be)
	derivePurgeChanged                           // another object replaced it: kept
	derivePurgeGone                              // nothing there any more
)

// purgeDerivedKey deletes a rendered key only while the object there is
// still the one the render stored (same ETag), so an object the customer
// wrote over it, even outside a tracked write, is kept. A key already gone
// is neither deleted nor skipped.
func (s *Service) purgeDerivedKey(ctx context.Context, b state.ObjectBucket, provider objectstorage.Provider, rc state.ObjectDeriveReceipt, dryRun bool) (derivePurgeOutcome, error) {
	if err := s.CustomerObjectRequestRecorder(b)(ctx); err != nil {
		return derivePurgeGone, err
	}
	page, err := provider.ListObjects(ctx, b.PhysicalName, rc.Key, "", 1)
	if err != nil {
		return derivePurgeGone, err
	}
	if len(page.Items) == 0 || page.Items[0].Key != rc.Key {
		return derivePurgeGone, nil
	}
	if !sameObjectETag(page.Items[0].ETag, rc.ETag) {
		return derivePurgeChanged, nil
	}
	if dryRun {
		return derivePurgeOwned, nil
	}
	_, err = s.DeleteMutableBucketObject(ctx, b, provider, rc.Key, "", uuid.NewString())
	switch {
	case errors.Is(err, state.ErrNotFound) || errors.Is(err, objectstorage.ErrNotFound):
		return derivePurgeGone, nil
	case err != nil:
		return derivePurgeGone, err
	}
	return derivePurgeOwned, nil
}

func sameObjectETag(a, b string) bool {
	norm := func(v string) string { return strings.Trim(strings.TrimPrefix(strings.TrimSpace(v), "W/"), `"`) }
	return a != "" && b != "" && norm(a) == norm(b)
}
