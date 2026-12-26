// adr: 20261216183900
package apidserver

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agentconnections"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
)

type agentBucketAccess struct {
	s      *server
	caller agents.CallbackCaller
	store  interface {
		state.ObjectBucketStore
		state.ObjectBucketAccessStore
	}
	org, key string
	write    bool
}

func (s *server) agentStorageAccess(r *http.Request, c agents.CallbackCaller) agents.StorageAccess {
	p, ok := httpkit.PrincipalFrom(r)
	if !ok || p.Key == nil || c.AppID != "" || p.Key.AppID != "" || p.Key.AccountID != c.Account.ID ||
		p.Key.PlatformTenantID != "" || p.Key.HostingSiteID != "" || p.Key.ProjectLimited || agentconnections.Kind(*p.Key) == "" ||
		!httpkit.APIKeyCarriesScope(*p.Key, api.ScopeStorageRead) || !s.object.ObjectStorageEnabled() {
		return nil
	}
	st, ok := s.store.(interface {
		state.ObjectBucketStore
		state.ObjectBucketAccessStore
	})
	if !ok {
		return nil
	}
	org, err := s.store.OrgByPersonalAccount(r.Context(), c.Account.ID)
	if err != nil || !org.Personal || org.ID == "" || org.PersonalOwnerAccountID == nil || *org.PersonalOwnerAccountID != c.Account.ID ||
		p.Key.OrgID != "" && p.Key.OrgID != org.ID {
		return nil
	}
	return &agentBucketAccess{s: s, caller: c, store: st, org: org.ID, key: p.Key.ID, write: httpkit.APIKeyCarriesScope(*p.Key, api.ScopeStorageWrite)}
}

func (a *agentBucketAccess) allowed(ctx context.Context, app state.App, b state.ObjectBucket, write bool) bool {
	if !a.s.object.ObjectStorageEnabled() || app.AccountID != a.caller.Account.ID || app.OrgID != "" && app.OrgID != a.org ||
		b.AccountID != app.AccountID || b.AppID != app.ID || b.OrgID != "" && b.OrgID != a.org || !state.ProductionDeploymentScope(b.Scope) || b.State != "ready" ||
		b.EnvironmentCloneSourceBucketID != "" || write && (!a.write || b.PublicRead || b.ServeAt != "") {
		return false
	}
	// Neither an administrative scope nor listing a write-only grant is
	// sufficient. Require an explicit, live read grant even for discovery.
	ok, err := a.store.ObjectBucketKeyCan(ctx, b.AccountID, b.ID, a.key, state.ObjectBucketPermissionRead)
	if err != nil || !ok {
		return false
	}
	if write {
		ok, err = a.store.ObjectBucketKeyCan(ctx, b.AccountID, b.ID, a.key, state.ObjectBucketPermissionWrite)
	}
	return err == nil && ok
}

func (a *agentBucketAccess) Buckets(ctx context.Context, app state.App) ([]state.ObjectBucket, error) {
	if app.OrgID != "" && app.OrgID != a.org {
		return nil, state.ErrNotFound
	}
	rows, err := a.store.ListObjectBucketsForKey(ctx, a.caller.Account.ID, app.ID, a.key)
	if err != nil {
		return nil, err
	}
	out := make([]state.ObjectBucket, 0, len(rows))
	for _, b := range rows {
		if a.allowed(ctx, app, b, false) {
			out = append(out, b)
		}
	}
	return out, nil
}

func (a *agentBucketAccess) Bucket(ctx context.Context, app state.App, id string, write bool) (state.ObjectBucket, error) {
	b, err := a.store.GetObjectBucket(ctx, a.caller.Account.ID, app.ID, id)
	if err != nil || b.ID != id || !a.allowed(ctx, app, b, write) {
		return state.ObjectBucket{}, state.ErrNotFound
	}
	return b, nil
}

// Dispatch only to a fixed native handler. Preserve the authenticated
// context while dropping caller headers, query parameters and request body.
func (a *agentBucketAccess) call(ctx context.Context, app state.App, id, suffix string, q url.Values, input any, handler httpkit.AccountHandler, out any) error {
	method := http.MethodGet
	var data []byte
	if input != nil {
		method = http.MethodPost
		var err error
		data, err = json.Marshal(input)
		if err != nil {
			return err
		}
	}
	pattern := method + " /v1/apps/{slug}/buckets/{bucket}/" + suffix
	if !a.caller.Observe(ctx, app, pattern) {
		return state.ErrNotFound
	}
	req, err := http.NewRequestWithContext(ctx, method, "/v1/apps/"+app.Slug+"/buckets/"+id+"/"+suffix, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Pattern = pattern
	req.SetPathValue("slug", app.Slug)
	req.SetPathValue("bucket", id)
	req.URL.RawQuery = q.Encode()
	if input != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	handler(rec, req, a.caller.Account)
	if rec.Code != http.StatusOK && rec.Code != http.StatusAccepted {
		return state.ErrNotFound
	}
	return json.Unmarshal(rec.Body.Bytes(), out)
}

func (a *agentBucketAccess) Objects(ctx context.Context, app state.App, id, prefix, cursor string, limit int) (objectstorage.ObjectPage, error) {
	var page objectstorage.ObjectPage
	q := url.Values{"prefix": {prefix}, "cursor": {cursor}, "limit": {strconv.Itoa(limit)}}
	err := a.call(ctx, app, id, "objects", q, nil, a.s.object.ListBucketObjects, &page)
	return page, err
}

func (a *agentBucketAccess) Versions(ctx context.Context, app state.App, id string, v api.ObjectVersionListRequest) (api.ObjectVersionList, error) {
	var page api.ObjectVersionList
	q := url.Values{"prefix": {v.Prefix}, "key_marker": {v.KeyMarker}, "version_id_marker": {v.VersionIDMarker}, "limit": {strconv.Itoa(int(v.Limit))}}
	err := a.call(ctx, app, id, "objects/versions", q, nil, a.s.object.ListBucketObjectVersions, &page)
	return page, err
}

func (a *agentBucketAccess) Head(ctx context.Context, app state.App, id string, target api.ObjectSyncHeadTarget) (api.ObjectSyncHeadResult, error) {
	var result api.ObjectSyncHeadBatch
	input := api.ObjectSyncHeadBatchRequest{Entries: []api.ObjectSyncHeadTarget{target}}
	err := a.call(ctx, app, id, "objects/sync-head", nil, input, a.s.object.BatchBucketObjectSyncHead, &result)
	if err != nil || len(result.Entries) != 1 || result.Entries[0].ObjectSyncHeadTarget != target {
		return api.ObjectSyncHeadResult{}, state.ErrNotFound
	}
	return result.Entries[0], nil
}

func (a *agentBucketAccess) Link(ctx context.Context, app state.App, id string, t api.ObjectSyncHeadTarget, ttl int64) (api.ObjectSignedRequest, error) {
	var result api.ObjectSignedRequest
	input := api.ObjectSignRequest{Method: http.MethodGet, Key: t.Key, VersionID: t.VersionID, ExpiresIn: ttl}
	err := a.call(ctx, app, id, "signed-url", nil, input, a.s.object.SignBucketObject, &result)
	return result, err
}

func (a *agentBucketAccess) ReadObject(ctx context.Context, app state.App, id string, target api.ObjectSyncHeadTarget, limit int64) ([]byte, error) {
	b, err := a.Bucket(ctx, app, id, false)
	if err != nil || b.PublicRead || b.ServeAt != "" || strings.HasPrefix(target.Key, "postgres-backups/") {
		return nil, state.ErrNotFound
	}
	head, err := a.Head(ctx, app, id, target)
	if err != nil || head.Status != api.ObjectSyncHeadObserved || head.SizeBytes == nil || *head.SizeBytes < 0 {
		return nil, state.ErrNotFound
	}
	if *head.SizeBytes > min(limit, api.AgentArtifactMaxBytes) {
		return nil, state.ErrInvalidArgument
	}
	signed, err := a.Link(ctx, app, id, target, 30)
	if err != nil {
		return nil, state.ErrNotFound
	}
	data, err := a.s.object.ReadAgentObject(ctx, signed, head.ETag, *head.SizeBytes)
	if err != nil {
		return nil, state.ErrNotFound
	}
	live, err := a.Bucket(ctx, app, id, false)
	if err != nil || live.PublicRead || live.ServeAt != "" || live.BackendID != b.BackendID ||
		live.BackendFingerprint != b.BackendFingerprint || live.PhysicalName != b.PhysicalName {
		return nil, state.ErrNotFound
	}
	return data, nil
}

func (a *agentBucketAccess) CheckUpload(b state.ObjectBucket, key string, size int64) error {
	return a.s.object.CheckAgentUpload(b, key, size)
}

func (a *agentBucketAccess) Upload(ctx context.Context, app state.App, id, key string, data []byte) (string, error) {
	b, err := a.Bucket(ctx, app, id, true)
	if err != nil || !a.caller.Observe(ctx, app, "POST /v1/apps/{slug}/buckets/{bucket}/signed-url") {
		return "", state.ErrNotFound
	}
	fresh, err := a.s.store.AppByID(ctx, app.ID)
	if err != nil || fresh.AccountID != app.AccountID || fresh.Slug != app.Slug || fresh.OrgID != app.OrgID || fresh.Status != state.AppActive {
		return "", state.ErrNotFound
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "/v1/apps/"+app.Slug+"/buckets/"+id+"/signed-url", nil)
	if err != nil {
		return "", err
	}
	return a.s.object.PutAgentObject(req, b, key, data)
}

func (a *agentBucketAccess) Delete(ctx context.Context, app state.App, id string, input api.ObjectDeletionRequest) (api.ObjectDeletion, error) {
	var result api.ObjectDeletion
	if _, err := a.Bucket(ctx, app, id, true); err != nil || !state.ValidObjectVersionID(input.VersionID) || input.VersionID == "null" || strings.HasPrefix(input.Key, "postgres-backups/") {
		return result, state.ErrNotFound
	}
	err := a.call(ctx, app, id, "objects/deletions", nil, input, a.s.object.CreateObjectDeletion, &result)
	return result, err
}

func (a *agentBucketAccess) Receipt(ctx context.Context, app state.App, id, attempt string) (api.ObjectDeletion, error) {
	st, ok := a.s.store.(state.ObjectDeletionStore)
	if !ok || !a.caller.Observe(ctx, app, "GET /v1/apps/{slug}/buckets/{bucket}/objects/deletions/{deletion}") {
		return api.ObjectDeletion{}, state.ErrNotFound
	}
	receipt, err := st.GetObjectDeletion(ctx, a.caller.Account.ID, id, attempt)
	return receipt.ObjectDeletion, err
}

// A link can be given to its inbox workload while the issuer's bucket grant
// is live. API callers also need their own authority over the source bucket.
func (s *server) authorizeAgentDownloadLink(r *http.Request, c agents.CallbackCaller, access state.AgentInboxAccess) error {
	store, ok := s.store.(interface {
		state.ObjectBucketStore
		state.ObjectBucketAccessStore
	})
	if !ok || !s.object.ObjectStorageEnabled() || access.AppID == "" || access.BucketID == "" || access.IssuerKeyID == "" {
		return state.ErrNotFound
	}
	ctx := r.Context()
	bucket, err := store.GetObjectBucket(ctx, c.Account.ID, access.AppID, access.BucketID)
	if err != nil {
		return err
	}
	if bucket.State != "ready" || !state.ProductionDeploymentScope(bucket.Scope) || bucket.EnvironmentCloneSourceBucketID != "" {
		return state.ErrNotFound
	}
	if err := requireInboxBucketRead(ctx, store, bucket, access.IssuerKeyID); err != nil {
		return err
	}
	if c.AppID != "" {
		return nil
	}
	if s.agentStorageAccess(r, c) == nil {
		return state.ErrNotFound
	}
	if err := s.authorizeInboxSourceApp(r, c, access.AppID); err != nil {
		return err
	}
	return requireInboxBucketRead(ctx, store, bucket, c.KeyID)
}

func requireInboxBucketRead(ctx context.Context, store state.ObjectBucketAccessStore, bucket state.ObjectBucket, keyID string) error {
	if keyID == "" {
		return state.ErrNotFound
	}
	allowed, err := store.ObjectBucketKeyCan(ctx, bucket.AccountID, bucket.ID, keyID, state.ObjectBucketPermissionRead)
	if err != nil {
		return err
	}
	if !allowed {
		return state.ErrNotFound
	}
	return nil
}
