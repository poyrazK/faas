package state_test

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261231182920 §3 — a sandbox session's storage credential reads one
// folder, and only while the session runs on the instance it was made for and
// whoever gave the folder may still read storage.
func TestSandboxBucketCredentialPG(t *testing.T) {
	st, pool, ctx := pgStoreWithPool(t)
	b := seedRecoveryBucket(t, st)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, query, args...); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	exec(`UPDATE object_buckets SET state='ready' WHERE id=$1`, b.ID)
	var sandboxID string
	if err := pool.QueryRow(ctx, `INSERT INTO sandbox_sessions (account_id, preset, ram_mb, idle_timeout_sec, expires_at, state, node_id, instance_id, lease_token, lease_expires_at)
		VALUES ($1,'codex',1024,600,now()+interval '1 hour','ready','node','vm','t',now()+interval '10 minutes') RETURNING id::text`, b.AccountID).Scan(&sandboxID); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO sandbox_bucket_mounts (sandbox_id, position, bucket_id, key_prefix, mount_path, issued_by_account_session) VALUES ($1,0,$2,'sets/','/data',true)`, sandboxID, b.ID)
	now := time.Now().UTC().Truncate(time.Second)
	credential := state.ObjectWorkloadCredential{ID: uuid.NewString(), AccountID: b.AccountID, BucketID: b.ID, SandboxID: sandboxID, InstanceID: "vm",
		AccessKeyID:  state.ObjectWorkloadCredentialAccessKeyPrefix + strings.Repeat("S", 20-len(state.ObjectWorkloadCredentialAccessKeyPrefix)),
		SecretSealed: []byte("seal"), KID: "age1", Permission: state.ObjectBucketPermissionRead, KeyPrefix: "sets/", CreatedAt: now, ExpiresAt: now.Add(30 * time.Minute)}
	writer := credential
	writer.Permission = state.ObjectBucketPermissionReadWrite
	if err := st.CreateObjectWorkloadCredential(ctx, writer); err == nil {
		t.Fatal("a sandbox credential that writes was stored")
	}
	if err := st.CreateObjectWorkloadCredential(ctx, credential); err != nil {
		t.Fatal(err)
	}
	works := func(name string, want bool) {
		t.Helper()
		c, bucket, err := st.ResolveObjectS3Credential(ctx, credential.AccessKeyID)
		if (err == nil) != want {
			t.Errorf("%s: resolved %v, want %v (%v)", name, err == nil, want, err)
		}
		if err == nil && (bucket.ID != b.ID || c.KeyPrefix != "sets/" || c.Permission != state.ObjectBucketPermissionRead || c.ManagedAppID != b.AppID) {
			t.Errorf("%s: %+v on %s", name, c, bucket.ID)
		}
	}
	works("ready", true)
	for _, tc := range []struct {
		instance, prefix string
		want             int
	}{{"vm", "sets/", 1}, {"vm", "other/", 0}, {"vm-2", "sets/", 0}} {
		if n, err := st.CountLiveSandboxBucketCredentials(ctx, sandboxID, tc.instance, b.ID, tc.prefix); err != nil || n != tc.want {
			t.Errorf("%s %s: %d credentials, %v, want %d", tc.instance, tc.prefix, n, err, tc.want)
		}
	}
	for _, tc := range []struct{ name, change, undo string }{
		{"another instance", `UPDATE sandbox_sessions SET instance_id='vm-2' WHERE id=$1`, `UPDATE sandbox_sessions SET instance_id='vm' WHERE id=$1`},
		{"no lease", `UPDATE sandbox_sessions SET lease_expires_at=now()-interval '1 second' WHERE id=$1`, `UPDATE sandbox_sessions SET lease_expires_at=now()+interval '10 minutes' WHERE id=$1`},
		{"closing", `UPDATE sandbox_sessions SET close_requested_at=now() WHERE id=$1`, `UPDATE sandbox_sessions SET close_requested_at=NULL WHERE id=$1`},
		{"another folder", `UPDATE sandbox_bucket_mounts SET key_prefix='other/' WHERE sandbox_id=$1`, `UPDATE sandbox_bucket_mounts SET key_prefix='sets/' WHERE sandbox_id=$1`},
		{"key gone", `UPDATE sandbox_bucket_mounts SET issued_by_account_session=false WHERE sandbox_id=$1`, `UPDATE sandbox_bucket_mounts SET issued_by_account_session=true WHERE sandbox_id=$1`},
	} {
		exec(tc.change, sandboxID)
		works(tc.name, false)
		exec(tc.undo, sandboxID)
	}
	works("undone", true)
	exec(`DELETE FROM sandbox_bucket_mounts WHERE sandbox_id=$1`, sandboxID)
	works("folder taken away", false)
}
