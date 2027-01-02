// adr: 20261231182920 §1–§3, §6 — a session reads only the buckets it was
// given, while it lives where vmmd says and whoever gave them may still read
// storage.
package agents_test

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func bucketFixture(t *testing.T) (pool *pgxpool.Pool, s *agents.Store, production, staging string) {
	t.Helper()
	pool, s = privateFixture(t)
	production, staging = uuid.NewString(), uuid.NewString()
	execSQL(t, pool, `INSERT INTO object_buckets (id, account_id, app_id, name, scope) VALUES ($1,$3,$4,'data','default'), ($2,$3,$4,'data','staging')`,
		production, staging, account, privateAppID)
	execSQL(t, pool, `INSERT INTO object_buckets (id, account_id, app_id, name, state) VALUES (gen_random_uuid(),$1,$2,'new','pending')`, account, privateAppID)
	execSQL(t, pool, `INSERT INTO object_buckets (id, account_id, app_id, name) SELECT gen_random_uuid(), a.account_id, a.id, 'data' FROM apps a WHERE a.slug IN ('company','foreign')`)
	execSQL(t, pool, `UPDATE api_keys SET scopes=ARRAY['apps:read','storage:read']`)
	return pool, s, production, staging
}

func bucketSession(buckets ...api.SandboxBucket) agents.SandboxAdmission {
	return agents.SandboxAdmission{AppReadAllowed: true, Buckets: buckets, BucketsIssuerKeyID: privateKeyID}
}

func TestSandboxBucketMounts(t *testing.T) {
	pool, s, _, staging := bucketFixture(t)
	ctx := t.Context()
	for name, b := range map[string]api.SandboxBucket{
		"no such bucket":        {App: "billing", Environment: "default", Bucket: "none", MountPath: "/data"},
		"no such environment":   {App: "billing", Environment: "preview", Bucket: "data", MountPath: "/data"},
		"not ready":             {App: "billing", Environment: "default", Bucket: "new", MountPath: "/data"},
		"an organization's app": {App: "company", Environment: "default", Bucket: "data", MountPath: "/data"},
		"another account's app": {App: "foreign", Environment: "default", Bucket: "data", MountPath: "/data"},
	} {
		var refused *agents.SandboxBucketError
		if _, err := s.CreateSandbox(ctx, sandboxAdmission(bucketSession(b))); !errors.As(err, &refused) || refused.App != b.App {
			t.Errorf("%s: %v", name, err)
		}
	}
	a := bucketSession(api.SandboxBucket{App: "billing", Environment: "default", Bucket: "data", MountPath: "/data"})
	a.TenantID = tenant
	if _, err := s.CreateSandbox(ctx, sandboxAdmission(a)); !errors.Is(err, agents.ErrSandboxCLIApp) {
		t.Errorf("tenant session: %v", err)
	}
	sb := admitSandbox(t, s, bucketSession(api.SandboxBucket{App: "billing", Environment: "default", Bucket: "data", Prefix: "sets/", MountPath: "/data"},
		api.SandboxBucket{App: "billing", Environment: "staging", Bucket: "data", MountPath: "/staging"}))
	want := []api.SandboxBucket{{App: "billing", Environment: "default", Bucket: "data", Prefix: "sets/", MountPath: "/data"},
		{App: "billing", Environment: "staging", Bucket: "data", MountPath: "/staging"}}
	if !sb.RequiresAppRead || !reflect.DeepEqual(sb.Buckets, want) {
		t.Fatalf("session = %+v", sb.Buckets)
	}
	if err := s.SetSandboxBucketError(ctx, sb.ID, 1, api.SandboxBucketErrorLimit); err != nil {
		t.Fatal(err)
	}
	got, err := s.Sandbox(ctx, account, sb.ID)
	if err != nil || got.Buckets[0].LastError != "" || got.Buckets[1].LastError != api.SandboxBucketErrorLimit || got.Buckets[1].LastErrorAt == nil {
		t.Errorf("after an error: %+v, %v", got.Buckets, err)
	}
	mounts, err := s.SandboxBucketMounts(ctx, sb.ID)
	if err != nil || !reflect.DeepEqual(mounts, []agents.SandboxBucketMount{{Position: 0, MountPath: "/data"}, {Position: 1, MountPath: "/staging"}}) {
		t.Errorf("mounts = %+v, %v", mounts, err)
	}
	execSQL(t, pool, `DELETE FROM object_buckets WHERE id=$1`, staging)
	if got, err := s.SandboxBucketMounts(ctx, sb.ID); err != nil || len(got) != 1 {
		t.Errorf("after the bucket went: %+v, %v", got, err)
	}
}

func TestSandboxBucketTickets(t *testing.T) {
	pool, s, production, _ := bucketFixture(t)
	ctx := t.Context()
	sb := admitSandbox(t, s, bucketSession(api.SandboxBucket{App: "billing", Environment: "default", Bucket: "data", Prefix: "sets/", MountPath: "/data"}))
	read := agents.SandboxBucketRead{SandboxID: sb.ID, AccountID: account, NodeID: "node", Instance: "vm"}
	check := func(name string, r agents.SandboxBucketRead, want error) {
		t.Helper()
		ticket := connectorDigest(name)
		if err := s.AuthorizeSandboxBucketRead(ctx, r, ticket); !errors.Is(err, want) {
			t.Errorf("%s: %v, want %v", name, err, want)
		}
		got, err := s.RedeemSandboxBucketTicket(ctx, ticket)
		if want != nil {
			if !errors.Is(err, agents.ErrNotFound) {
				t.Errorf("%s left a ticket: %+v, %v", name, got, err)
			}
			return
		}
		if err != nil || got != (agents.SandboxBucketGrant{SandboxID: sb.ID, AccountID: account, Instance: r.Instance, BucketID: production, Bucket: "data", KeyPrefix: "sets/"}) {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
		if _, err := s.RedeemSandboxBucketTicket(ctx, ticket); !errors.Is(err, agents.ErrNotFound) {
			t.Errorf("%s: a ticket worked twice: %v", name, err)
		}
	}
	check("queued", read, agents.ErrNotFound)
	execSQL(t, pool, `UPDATE sandbox_sessions SET state='starting', placed_node_id='node', placed_instance_id='vm', lease_token='test',
		lease_expires_at=now()+interval '1 minute' WHERE id=$1`, sb.ID)
	check("starting", read, nil)
	placePrivate(t, pool, sb.ID, "node", "vm")
	check("ready", read, nil)
	for name, change := range map[string]func(*agents.SandboxBucketRead){
		"another folder": func(r *agents.SandboxBucketRead) { r.Position = 1 },
		"no folder":      func(r *agents.SandboxBucketRead) { r.Position = -1 },
		"stale instance": func(r *agents.SandboxBucketRead) { r.Instance = "old" },
		"other node":     func(r *agents.SandboxBucketRead) { r.NodeID = "other" },
		"other account":  func(r *agents.SandboxBucketRead) { r.AccountID = other },
		"not an id":      func(r *agents.SandboxBucketRead) { r.SandboxID = "x" },
	} {
		r := read
		change(&r)
		check(name, r, agents.ErrNotFound)
	}
	for _, tc := range []struct{ name, change, undo string }{
		{"held owner", `UPDATE accounts SET abuse_hold_at=now()`, `UPDATE accounts SET abuse_hold_at=NULL`},
		{"revoked key", `UPDATE api_keys SET status='revoked'`, `UPDATE api_keys SET status='active'`},
		{"key without storage", `UPDATE api_keys SET scopes=ARRAY['apps:read']`, `UPDATE api_keys SET scopes=ARRAY['storage:read']`},
		{"expired lease", `UPDATE sandbox_sessions SET lease_expires_at=now()-interval '1 second'`, `UPDATE sandbox_sessions SET lease_expires_at=now()+interval '1 minute'`},
		{"closing", `UPDATE sandbox_sessions SET close_requested_at=now()`, `UPDATE sandbox_sessions SET close_requested_at=NULL`},
		{"bucket going away", `UPDATE object_buckets SET state='deleting'`, `UPDATE object_buckets SET state='ready'`},
	} {
		execSQL(t, pool, tc.change)
		check(tc.name, read, agents.ErrNotFound)
		execSQL(t, pool, tc.undo)
	}
	// An expired ticket gives nothing.
	if err := s.AuthorizeSandboxBucketRead(ctx, read, connectorDigest("late")); err != nil {
		t.Fatal(err)
	}
	execSQL(t, pool, `UPDATE sandbox_bucket_tickets SET expires_at=now()-interval '2 minutes'`)
	if got, err := s.RedeemSandboxBucketTicket(ctx, connectorDigest("late")); !errors.Is(err, agents.ErrNotFound) {
		t.Errorf("an expired ticket: %+v, %v", got, err)
	}
}

func TestSandboxForkKeepsBuckets(t *testing.T) {
	pool, s, _, _ := bucketFixture(t)
	ctx := t.Context()
	src := admitSandbox(t, s, bucketSession(api.SandboxBucket{App: "billing", Environment: "default", Bucket: "data", Prefix: "sets/", MountPath: "/data"}))
	placePrivate(t, pool, src.ID, "node", "vm")
	// A `gregale login` key: the fork records no creator, and still ends with it.
	issuer := privateKeyID
	fork := func(storage bool) ([]agents.Sandbox, error) {
		return s.ForkSandbox(ctx, agents.SandboxForkAdmission{AccountID: account, SourceID: src.ID, Count: 1, Kind: "ephemeral", QueuedMax: 100,
			ExpiresAt: time.Now().Add(time.Hour), BucketsIssuerKeyID: issuer, StorageReadAllowed: storage})
	}
	if _, err := fork(false); !errors.Is(err, agents.ErrSandboxBucketAttached) {
		t.Fatalf("fork without storage read: %v", err)
	}
	issuer = "not-stored"
	if _, err := fork(true); !errors.Is(err, agents.ErrSandboxBucketAttached) {
		t.Fatalf("fork by a key without a row: %v", err)
	}
	issuer = privateKeyID
	forks, err := fork(true)
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.Sandbox(ctx, account, forks[0].ID)
	if err != nil || !got.RequiresAppRead || !reflect.DeepEqual(got.Buckets, src.Buckets) {
		t.Fatalf("fork = %+v, %v", got.Buckets, err)
	}
	placePrivate(t, pool, got.ID, "node", "fork")
	read := agents.SandboxBucketRead{SandboxID: got.ID, AccountID: account, NodeID: "node", Instance: "fork"}
	if err := s.AuthorizeSandboxBucketRead(ctx, read, connectorDigest("fork")); err != nil {
		t.Error(err)
	}
	execSQL(t, pool, `UPDATE api_keys SET status='revoked'`)
	if err := s.AuthorizeSandboxBucketRead(ctx, read, connectorDigest("revoked")); !errors.Is(err, agents.ErrNotFound) {
		t.Errorf("the forker's key was revoked: %v", err)
	}
}
