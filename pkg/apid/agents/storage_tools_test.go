// adr: 20261216183900
package agents_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
)

type storageFixture struct {
	b                         state.ObjectBucket
	etag                      string
	version                   string
	uploads, deletions, links int
	receipt                   api.ObjectDeletion
	expected                  []byte
	maxBytes                  int64
	read                      func(api.ObjectSyncHeadTarget) ([]byte, error)
}

func (s *storageFixture) Buckets(context.Context, state.App) ([]state.ObjectBucket, error) {
	return []state.ObjectBucket{s.b}, nil
}
func (s *storageFixture) Bucket(_ context.Context, _ state.App, id string, _ bool) (state.ObjectBucket, error) {
	if id != s.b.ID {
		return state.ObjectBucket{}, errors.New("private-unknown-bucket")
	}
	return s.b, nil
}
func (s *storageFixture) Objects(_ context.Context, _ state.App, _, prefix, cursor string, n int) (objectstorage.ObjectPage, error) {
	if n != 2 || cursor != "next" {
		return objectstorage.ObjectPage{}, state.ErrNotFound
	}
	return objectstorage.ObjectPage{Items: []objectstorage.Object{{Key: prefix + "file"}}}, nil
}
func (s *storageFixture) Versions(_ context.Context, _ state.App, _ string, q api.ObjectVersionListRequest) (api.ObjectVersionList, error) {
	return api.ObjectVersionList{Items: []api.ObjectVersion{{Key: q.Prefix + "file", VersionID: s.version}}}, nil
}
func (s *storageFixture) Head(_ context.Context, _ state.App, _ string, t api.ObjectSyncHeadTarget) (api.ObjectSyncHeadResult, error) {
	size := int64(5)
	return api.ObjectSyncHeadResult{ObjectSyncHeadTarget: t, SizeBytes: &size, ETag: s.etag, Status: api.ObjectSyncHeadObserved}, nil
}
func (s *storageFixture) Link(_ context.Context, _ state.App, _ string, _ api.ObjectSyncHeadTarget, ttl int64) (api.ObjectSignedRequest, error) {
	s.links++
	return api.ObjectSignedRequest{Method: "GET", URL: "https://objects.example.test/file", ExpiresAt: time.Now().Add(time.Duration(ttl) * time.Second)}, nil
}
func (s *storageFixture) ReadObject(_ context.Context, _ state.App, _ string, target api.ObjectSyncHeadTarget, limit int64) ([]byte, error) {
	if s.read == nil {
		return nil, state.ErrNotFound
	}
	data, err := s.read(target)
	if err == nil && int64(len(data)) > limit {
		return nil, state.ErrInvalidArgument
	}
	return data, err
}
func (s *storageFixture) CheckUpload(_ state.ObjectBucket, _ string, size int64) error {
	if size <= 0 || size > s.maxBytes {
		return state.ErrInvalidArgument
	}
	return nil
}
func (s *storageFixture) Upload(_ context.Context, _ state.App, _, key string, b []byte) (string, error) {
	s.uploads++
	if key != "docs/file" || !bytes.Equal(b, s.expected) {
		return "", state.ErrInvalidArgument
	}
	return "uploaded", nil
}
func (s *storageFixture) Delete(_ context.Context, _ state.App, id string, r api.ObjectDeletionRequest) (api.ObjectDeletion, error) {
	s.deletions++
	if r.VersionID != s.version || r.Key != "docs/file" {
		return api.ObjectDeletion{}, state.ErrInvalidArgument
	}
	s.receipt = api.ObjectDeletion{ID: r.ID, BucketID: id, Key: r.Key, Selector: r.VersionID, State: "completed", LastErrorCode: "private-details"}
	return s.receipt, nil
}
func (s *storageFixture) Receipt(_ context.Context, _ state.App, _, attempt string) (api.ObjectDeletion, error) {
	if attempt != s.receipt.ID {
		return api.ObjectDeletion{}, state.ErrNotFound
	}
	return s.receipt, nil
}

func newStorageFixture(t *testing.T) (*agents.CallbackCaller, *agents.Observations, *storageFixture, inventoryCall) {
	t.Helper()
	c, o, call := newInventoryCall(t)
	s := &storageFixture{b: state.ObjectBucket{ID: uuid.NewString(), Name: "assets", PhysicalName: "private-name"}, version: uuid.NewString(), etag: "old"}
	s.expected, s.maxBytes = []byte("private-bytes"), api.AgentArtifactMaxBytes
	c.Storage = s
	o.StorageEnabled = func() bool { return true }
	return c, o, s, call
}

func TestAgentStorageReads(t *testing.T) {
	c, o, s, call := newStorageFixture(t)
	target := map[string]any{"bucket_id": s.b.ID, "key": "docs/file"}
	check := func(name string, args map[string]any, want string) {
		t.Helper()
		if got := call(name, args); !strings.Contains(got, want) {
			t.Fatal(name, got)
		}
	}
	check("list_buckets", map[string]any{}, s.b.ID)
	check("list_objects", map[string]any{"bucket_id": s.b.ID, "prefix": "docs/", "cursor": "next", "limit": 2}, "docs/file")
	check("list_object_versions", map[string]any{"bucket_id": s.b.ID}, s.version)
	check("get_object_metadata", target, `"size_bytes":5`)
	check("create_download_link", target, "unavailable")
	o.StorageLinks = true
	for k, v := range map[string]any{"expires_in": 301, "key": "../a", "version_id": "null", "bucket_id": uuid.NewString(), "method": "PUT", "app": nil} {
		bad := maps.Clone(target)
		bad[k] = v
		check("create_download_link", bad, "unavailable")
	}
	check("create_download_link", target, "https://objects.example.test/file")
	c.AppID = o.Store.(*evidenceStore).app.ID
	check("create_download_link", target, "unavailable")
	c.AppID = ""
	o.StorageEnabled = func() bool { return false }
	check("create_download_link", target, "unavailable")
	if s.links != 1 {
		t.Fatal("unexpected link issuance")
	}
}

func TestAgentStorageApproval(t *testing.T) {
	for _, kind := range []string{"upload", "deletion"} {
		t.Run(kind, func(t *testing.T) { exerciseStorageApproval(t, kind) })
	}
}

func configureStorageApproval(t *testing.T, c *agents.CallbackCaller, st *evidenceStore) {
	t.Helper()
	ctx, owner := t.Context(), callbackAccount
	org, err := st.CreateOrg(ctx, state.Org{Slug: state.PersonalOrgSlug(owner), Personal: true, PersonalOwnerAccountID: &owner})
	if err != nil {
		t.Fatal(err)
	}
	st.app.OrgID = org.ID
	_, hash, err := api.GenerateAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	key, err := st.CreateAPIKey(ctx, owner, hash, "files", []string{api.ScopeAgent, api.ScopeDeployWrite, api.ScopeStorageRead, api.ScopeStorageWrite})
	if err != nil {
		t.Fatal(err)
	}
	c.Production = &agents.ProductionAccess{Store: st, KeyID: key.ID, ReviewURL: func(id string) string { return "/review/" + id }}
}

func exerciseStorageApproval(t *testing.T, kind string) {
	c, o, s, call := newStorageFixture(t)
	st := o.Store.(*evidenceStore)
	configureStorageApproval(t, c, st)
	ctx, owner := t.Context(), callbackAccount
	plan, request := "plan_object_"+kind, "request_object_"+kind
	args := map[string]any{"bucket_id": s.b.ID, "key": "docs/file"}
	field, value, invalid, changed, success, replay := "version_id", s.version, "null", uuid.NewString(), "completed", "completed"
	if kind == "upload" {
		field, value, invalid, changed, success, replay = "content_base64", "cHJpdmF0ZS1ieXRlcw==", "%%%", "YWJj", "uploaded", "unknown"
	}
	args[field] = value
	reject := func(op string, a map[string]any) {
		t.Helper()
		if body := call(op, a); !strings.Contains(body, "unavailable") {
			t.Fatal(body)
		}
	}
	invoke := func(op, status string) map[string]any {
		t.Helper()
		body := call(op, args)
		var out map[string]any
		if json.Unmarshal([]byte(body), &out) != nil || out["status"] != status || strings.Contains(body, "cHJpdmF0ZS1ieXRlcw==") {
			t.Fatal(op, status, body)
		}
		return out
	}
	reject(plan, args)
	o.StorageWrites = true
	for k, v := range map[string]any{"key": "postgres-backups/old.dump", field: invalid, "force": true} {
		bad := maps.Clone(args)
		bad[k] = v
		reject(plan, bad)
	}
	s.b.PublicRead = true
	reject(plan, args)
	s.b.PublicRead = false
	if kind == "upload" {
		boundary := maps.Clone(args)
		boundary[field] = strings.Repeat("YWJj", 1024)
		if got := call(plan, boundary); !strings.Contains(got, `"size_bytes":3072`) {
			t.Fatal(got)
		}
		boundary[field] = strings.Repeat("YWJj", 1024) + "YQ=="
		reject(plan, boundary)
	}
	preview := invoke(plan, "planned")
	args["review_id"] = preview["review_id"]
	for _, accept := range []bool{false, true} {
		delete(args, "approval_id")
		ask := invoke(request, "requested")
		id := ask["approval_id"].(string)
		approval, err := st.AgentApproval(ctx, id)
		if err != nil || approval.Reason != preview["summary"] || !strings.Contains(approval.Reason, "docs/file") {
			t.Fatal(approval, err)
		}
		args["approval_id"] = id
		invoke(request, "pending")
		if err := st.DecideAgentApproval(ctx, id, accept, owner, ""); err != nil {
			t.Fatal(err)
		}
		if !accept {
			invoke(request, api.AgentApprovalDenied)
		}
	}
	swapped := maps.Clone(args)
	swapped[field] = changed
	reject(request, swapped)
	s.etag = "changed"
	if kind == "upload" {
		s.b.BackendFingerprint = "changed"
	}
	invoke(request, "blocked")
	if s.uploads+s.deletions != 0 {
		t.Fatal("premature dispatch")
	}
	s.etag, s.b.BackendFingerprint = "old", ""
	invoke(request, success)
	invoke(request, replay)
	if s.uploads+s.deletions != 1 {
		t.Fatal("duplicate dispatch")
	}
	if kind == "deletion" {
		s.receipt.Selector = uuid.NewString()
		invoke(request, "unknown")
	}
}
