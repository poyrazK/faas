package object

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestReplicaRecoverySigningChecksHeadAndRecordsActor(t *testing.T) {
	pool := pgtest.OpenMigrated(t)
	ctx := t.Context()
	if err := db.MigrateUp(ctx, pool); err != nil {
		t.Fatal(err)
	}
	st := state.NewPgStore(pool)
	_, host, account, app, bucket := newStorageControlFixture(t, st, "http://127.0.0.1:1")
	source := newStorageControlBucket(t, st, host.registry, account, app, "source")
	identity, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	service := &Service{Host: signedPartDownloadHost{storageControlHost: host, app: app, identity: identity}}
	const key, etag = "docs/object", `"saved-etag"`
	policyID, sourceVersion := uuid.NewString(), uuid.NewString()
	digest := sha256.Sum256([]byte("abc"))
	sha := base64.StdEncoding.EncodeToString(digest[:])
	versions, err := st.RecordObjectVersions(ctx, account.ID, bucket.ID, []state.ObjectVersionIdentity{{Key: key, ProviderVersionID: "native-version"}})
	if err != nil || len(versions) != 1 {
		t.Fatalf("could not seed public version: %+v, %v", versions, err)
	}
	versionID := versions[0].ID
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	inventoryID := uuid.NewString()
	exec(`INSERT INTO object_storage_capacity_reconciliations(id,bucket_id,state,deadline_at,created_at,finished_at,inventory_scope,inventory_verified)
VALUES($1,$2,'completed',now()+interval '1 hour',now()-interval '30 seconds',now(),'all_versions',true)`, inventoryID, bucket.ID)
	exec(`INSERT INTO object_bucket_versioning(bucket_id,desired_status,observed_status,state,revision,versions_required,propagation_until,capacity_job_id)
VALUES($1,'Enabled','Enabled','ready',1,true,now()-interval '1 minute',$2)`, bucket.ID, inventoryID)
	exec(`INSERT INTO object_replication_policies(id,account_id,app_id,source_bucket_id,target_bucket_id,source_fingerprint,target_fingerprint,api_base,prefix)
VALUES($1,$2,$3,$4,$5,$6,$7,'https://control.test','docs/')`, policyID, account.ID, app.ID, source.ID, bucket.ID, source.BackendFingerprint, bucket.BackendFingerprint)
	exec(`INSERT INTO object_replication_heads(policy_id,object_key,source_version_id,target_version_id,target_etag)
VALUES($1,$2,$3,$4,$5)`, policyID, key, sourceVersion, versionID, etag)
	exec(`INSERT INTO object_replication_work(policy_id,event_id,object_key,source_version_id,source_etag,size_bytes,state,upload_id,target_version_id,payload_proof)
VALUES($1,'recovery-test',$2,$3,'"source-etag"',3,'completed',$4,$5,jsonb_build_object('sha256',$6::text))`, policyID, key, sourceVersion, uuid.NewString(), versionID, sha)

	proof := api.ObjectRecoveryReadProof{PolicyID: policyID, SourceVersionID: sourceVersion, ETag: etag, SHA256: sha, SizeBytes: 3}
	req := api.ObjectRecoverySignRequest{
		ObjectSignRequest: api.ObjectSignRequest{Method: http.MethodGet, Key: key, VersionID: versionID, ExpiresIn: 60},
		Recovery:          &proof,
	}
	issue := func(req api.ObjectRecoverySignRequest, status int) []byte {
		t.Helper()
		raw, err := json.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		request := httptest.NewRequest(http.MethodPost, "/signed-url", bytes.NewReader(raw))
		request.SetPathValue("bucket", bucket.ID)
		request = request.WithContext(authmw.WithPrincipal(ctx, account, nil, nil))
		response := httptest.NewRecorder()
		service.SignBucketObject(response, request, account)
		if response.Code != status {
			t.Fatalf("got %d, want %d: %s", response.Code, status, response.Body.String())
		}
		return response.Body.Bytes()
	}

	var issued api.ObjectRecoverySignedRequest
	if err := json.Unmarshal(issue(req, http.StatusOK), &issued); err != nil || issued.AuditID == "" {
		t.Fatal("signer did not return an audited capability", err)
	}
	link, err := url.Parse(issued.URL)
	if err != nil || link.Query().Get("versionId") != versionID || issued.Method != http.MethodGet {
		t.Fatal("recovery signer did not pin the public version")
	}
	var actor, audit string
	err = pool.QueryRow(ctx, "SELECT actor,data::text FROM audit_log WHERE id=$1 AND kind='object_storage.replica_recovery_read_issued'", issued.AuditID).
		Scan(&actor, &audit)
	if err != nil || actor != "dashboard:"+account.ID || !strings.Contains(audit, policyID) ||
		!strings.Contains(audit, versionID) || !strings.Contains(audit, key) || !strings.Contains(audit, "expires_at") ||
		strings.Contains(audit, "X-Amz-Signature") || strings.Contains(audit, "https://") {
		t.Fatalf("unexpected recovery audit: %s, %s, %v", actor, audit, err)
	}

	wrongProof := proof
	wrongProof.ETag = `"wrong-etag"`
	mismatch := req
	mismatch.Recovery = &wrongProof
	issue(mismatch, http.StatusConflict)
	scrubID := uuid.NewString()
	exec("INSERT INTO object_replication_scrubs(id,policy_id,end_key,completed_at) VALUES($1,$2,$3,now())", scrubID, policyID, key)
	exec("INSERT INTO object_replication_scrub_findings(scrub_id,object_key,target_version_id,code) VALUES($1,$2,$3,'checksum_mismatch')",
		scrubID, key, versionID)
	issue(req, http.StatusConflict)
	exec("UPDATE object_replication_heads SET target_version_id=$3 WHERE policy_id=$1 AND object_key=$2", policyID, key, uuid.NewString())
	issue(req, http.StatusConflict)
	var attempts int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM audit_log WHERE kind='object_storage.replica_recovery_read_issued' AND account_id=$1", account.ID).Scan(&attempts); err != nil || attempts != 1 {
		t.Fatalf("rejected recovery requests issued audit records: %d, %v", attempts, err)
	}
}
