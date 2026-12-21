// adr: 20261217085400
package agents_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"maps"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/agentartifacts"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/storage"
)

type uploadFiles struct {
	storage.StorageBackend
	reads  int
	onRead func()
}

func (b *uploadFiles) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	b.reads++
	if b.onRead != nil {
		b.onRead()
	}
	return b.StorageBackend.Get(ctx, key)
}

func setupArtifactStorage(t *testing.T, f *eventFixture, endpoint, thread string) (*storageFixture, *evidenceStore, *agents.CallbackCaller, string) {
	t.Helper()
	c, o, s, _ := newStorageFixture(t)
	ep := f.inbox.endpoints[endpoint]
	ep.Enabled = true
	f.inbox.endpoints[endpoint] = ep
	st := o.Store.(*evidenceStore)
	st.app.ID, st.app.Slug = ep.AppID, "my-api"
	if ep.AppID == otherEventApp {
		st.app.Slug = "other-app"
	}
	configureStorageApproval(t, c, st)
	if _, err := st.MemStore.CreateApp(t.Context(), st.app); err != nil {
		t.Fatal(err)
	}
	if _, err := st.MemStore.CreateManagedRealtimeEndpointIfUnderQuota(t.Context(), ep, 10, 10); err != nil {
		t.Fatal(err)
	}
	o.StorageWrites = true
	f.h.Observations = o
	token, code := f.issueAs(t, *c, api.CreateAgentCallbackRequest{EndpointID: endpoint, ThreadID: thread})
	if code != 201 {
		t.Fatal(code)
	}
	return s, st, c, token
}

func artifactUploadCaller(t *testing.T, f *eventFixture, endpoint, thread string) (*storageFixture, *evidenceStore, inventoryCall) {
	t.Helper()
	s, st, c, token := setupArtifactStorage(t, f, endpoint, thread)
	return s, st, func(op string, args map[string]any) string {
		t.Helper()
		inv := invocation(token, thread, uuid.NewString(), args)
		inv["operation"] = "gregale_" + op
		n := len(f.inbox.messages)
		if code := f.invokeAs(t, inv, c); code != 200 || len(f.inbox.messages) != n+1 {
			t.Fatal(op, code)
		}
		body := resultText(t, f.inbox.messages[n])
		for _, secret := range []string{"agent-artifacts/", "report.bin", "private-name", "private-bytes"} {
			if op != "get_artifact" && strings.Contains(body, secret) {
				t.Fatal(op, "exposed file or placement details")
			}
		}
		return body
	}
}

func TestAgentStorageArtifactUpload(t *testing.T) {
	ctx := t.Context()
	f, sb := newArtifactFixture(t)
	data := bytes.Repeat([]byte{0, 0xff, 1, 2}, api.AgentArtifactMaxBytes/4)
	id := saveFile(t, f, sb, "large", data)
	other := saveFile(t, f, sb, "identical", data)
	empty := saveFile(t, f, sb, "empty", nil)
	files := &uploadFiles{StorageBackend: f.h.Files}
	f.h.Files = files
	s, st, call := artifactUploadCaller(t, f, eventEndpoint, "worker")
	s.expected = data
	const plan, request = "plan_artifact_upload", "request_artifact_upload"
	args := map[string]any{"key": "docs/file", "bucket_id": s.b.ID, "artifact_id": id}
	reject := func(op string, input map[string]any) {
		t.Helper()
		if got := call(op, input); !strings.Contains(got, "unavailable") {
			t.Fatal(op, got)
		}
	}
	for _, invalid := range []any{nil, "", "../file", uuid.NewString(), empty} {
		bad := maps.Clone(args)
		bad["artifact_id"] = invalid
		reject(plan, bad)
	}
	for _, field := range []string{"content_base64", "path", "url", "version_id"} {
		bad := maps.Clone(args)
		bad[field] = "YWJj"
		reject(plan, bad)
	}
	s.maxBytes--
	reject(plan, args)
	s.maxBytes++
	f.h.Files = nil
	reject(plan, args)
	f.h.Files = files
	invoke := func(op, status string) map[string]any {
		t.Helper()
		body := call(op, args)
		var out map[string]any
		if json.Unmarshal([]byte(body), &out) != nil || out["status"] != status {
			t.Fatal(op, status, body)
		}
		return out
	}
	preview := invoke(plan, "planned")
	digest := agentartifacts.Digest(data)
	if preview["sha256"] != digest || preview["size_bytes"] != float64(len(data)) || preview["artifact_id"] != id {
		t.Fatal(preview)
	}
	args["artifact_id"] = other
	if invoke(plan, "planned")["review_id"] == preview["review_id"] {
		t.Fatal("review must bind the exact artifact")
	}
	args["artifact_id"], args["review_id"] = id, preview["review_id"]
	for _, accept := range []bool{false, true} {
		delete(args, "approval_id")
		approval := invoke(request, "requested")["approval_id"].(string)
		a, err := st.AgentApproval(ctx, approval)
		if err != nil || a.Reason != preview["summary"] || !strings.Contains(a.Reason, id) || !strings.Contains(a.Reason, digest) || !strings.Contains(a.Reason, "my-api / assets / docs/file") {
			t.Fatal(a, err)
		}
		args["approval_id"] = approval
		invoke(request, "pending")
		if err := st.DecideAgentApproval(ctx, approval, accept, callbackAccount, ""); err != nil {
			t.Fatal(err)
		}
		if !accept {
			invoke(request, api.AgentApprovalDenied)
		}
	}
	swapped := maps.Clone(args)
	swapped["artifact_id"] = other
	reject(request, swapped)
	s.b.BackendFingerprint = "moved"
	invoke(request, "blocked")
	s.b.BackendFingerprint = ""
	if files.reads != 0 || s.uploads != 0 {
		t.Fatal("read or wrote before matching the owner's decision")
	}
	put := func(b []byte) {
		t.Helper()
		if err := files.Put(ctx, agentartifacts.Key(callbackAccount, id), bytes.NewReader(b)); err != nil {
			t.Fatal(err)
		}
	}
	corrupt := bytes.Clone(data)
	corrupt[0]++
	put(corrupt)
	invoke(request, "blocked")
	if files.reads != 1 || s.uploads != 0 {
		t.Fatal("corrupt source was not blocked before dispatch")
	}
	put(data)
	invoke(request, "uploaded")

	originalBucketName := s.b.Name
	s.b.Name = "daily-import-report-assets"
	longKey := strings.Repeat("r", 96)
	long := map[string]any{"bucket_id": s.b.ID, "key": longKey, "artifact_id": id}
	var longPlan, longRequest map[string]any
	if body := call(plan, long); json.Unmarshal([]byte(body), &longPlan) != nil || longPlan["status"] != "planned" {
		t.Fatal(body)
	}
	long["review_id"] = longPlan["review_id"]
	if body := call(request, long); json.Unmarshal([]byte(body), &longRequest) != nil || longRequest["status"] != "requested" {
		t.Fatal(body)
	}
	longApproval, err := st.AgentApproval(ctx, longRequest["approval_id"].(string))
	if err != nil || longApproval.Path != "/v1/apps/my-api/buckets/"+s.b.ID+"/signed-url" ||
		len(longApproval.Reason) > api.MaxAgentReasonChars || !strings.Contains(longApproval.Reason, longKey) ||
		!strings.Contains(longApproval.Reason, id) || !strings.Contains(longApproval.Reason, digest) {
		t.Fatal(longApproval, err)
	}
	s.b.Name = originalBucketName

	if got := f.call(t, "worker", "delete_artifact", "delete", map[string]string{"artifact_id": id}); !strings.Contains(got, `"deleted":true`) {
		t.Fatal(got)
	}
	invoke(request, "unknown")
	reject(request, swapped)
	if files.reads != 2 || s.uploads != 1 || s.deletions != 0 {
		t.Fatal("replayed a consumed write")
	}
}

func TestAgentStorageArtifactExpiresDuringRead(t *testing.T) {
	f, sb := newArtifactFixture(t)
	id := saveFile(t, f, sb, "save", []byte("private-bytes"))
	s, st, call := artifactUploadCaller(t, f, eventEndpoint, "worker")
	args := map[string]any{"key": "docs/file", "bucket_id": s.b.ID, "artifact_id": id}
	getID := func(op, field string) string {
		t.Helper()
		var out map[string]any
		if body := call(op, args); json.Unmarshal([]byte(body), &out) != nil || out[field] == nil {
			t.Fatal(body)
		}
		return out[field].(string)
	}
	args["review_id"] = getID("plan_artifact_upload", "review_id")
	approval := getID("request_artifact_upload", "approval_id")
	args["approval_id"] = approval
	if err := st.DecideAgentApproval(t.Context(), approval, true, callbackAccount, ""); err != nil {
		t.Fatal(err)
	}
	files := &uploadFiles{StorageBackend: f.h.Files, onRead: func() {
		f.sql(t, `UPDATE agent_artifacts SET expires_at=now()-interval '1 second',sweep_after=now() WHERE id=$1`, id)
	}}
	f.h.Files = files
	for range 2 {
		if got := call("request_artifact_upload", args); !strings.Contains(got, `"status":"blocked"`) {
			t.Fatal(got)
		}
	}
	if files.reads != 1 || s.uploads != 0 {
		t.Fatal("expired source was read again or dispatched")
	}
}

func TestAgentStorageSharedArtifact(t *testing.T) {
	f, sb := newArtifactFixture(t)
	id := saveFile(t, f, sb, "save", []byte("private-bytes"))
	offer := f.call(t, "worker", "handoff", "send", map[string]string{"agent": "other-app", "task": "Inspect file"})
	hid := handoffID(t, offer, "pending")
	thread := "handoff-" + hid
	f.deliverHandoff(t, 1)
	handoffID(t, f.receiveHandoff(t, thread, "accept_handoff", "accept", map[string]string{"handoff_id": hid}), "accepted")
	share := map[string]string{"artifact_id": id, "handoff_id": hid}
	if got := f.call(t, "worker", "share_artifact", "share", share); !strings.Contains(got, "expires_at") {
		t.Fatal(got)
	}
	s, _, call := artifactUploadCaller(t, f, receivingEndpoint, thread)
	if got := call("get_artifact", map[string]any{"artifact_id": id}); !strings.Contains(got, `"owned":false`) {
		t.Fatal(got)
	}
	if got := call("list_buckets", map[string]any{}); !strings.Contains(got, s.b.ID) {
		t.Fatal(got)
	}
	args := map[string]any{"key": "docs/file", "bucket_id": s.b.ID, "artifact_id": id}
	if got := call("plan_artifact_upload", args); !strings.Contains(got, "unavailable") {
		t.Fatal(got)
	}
}
