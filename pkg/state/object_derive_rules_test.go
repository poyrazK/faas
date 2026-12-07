package state_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261207225454
func TestObjectDeriveRulesMem(t *testing.T) { objectDeriveRulesSuite(t, state.NewMemStore()) }
func TestObjectDeriveRulesPG(t *testing.T)  { st, _ := pgStore(t); objectDeriveRulesSuite(t, st) }

func TestObjectDeriveReceiptsMem(t *testing.T) { objectDeriveReceiptsSuite(t, state.NewMemStore()) }
func TestObjectDeriveReceiptsPG(t *testing.T)  { st, _ := pgStore(t); objectDeriveReceiptsSuite(t, st) }

// A purge lists only keys a rule's render still owns, in key order after a
// cursor: not a key the customer overwrote, not one already deleted.
func objectDeriveReceiptsSuite(t *testing.T, st accountingStore) {
	ctx := t.Context()
	b, _ := seedAccounting(t, st)
	subject := state.ObjectDeriveSubject(uuid.NewString())
	write := func(key, subject, etag string) {
		t.Helper()
		c := state.ObjectUploadCompletion{ID: uuid.NewString(), AccountID: b.AccountID, AppID: b.AppID, BucketID: b.ID, SubjectID: subject, Key: key, Bytes: 1, Status: "pending"}
		if _, err := st.BeginTrackedGatewayUpload(ctx, c, accountingPolicy()); err != nil {
			t.Fatal(err)
		}
		if _, err := st.DispatchTrackedObjectUpload(ctx, b.AccountID, b.ID, c.ID); err != nil {
			t.Fatal(err)
		}
		c.Status, c.ETag = "completed", etag
		if _, err := st.FinishTrackedObjectUpload(ctx, c); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Millisecond)
	}
	for _, key := range []string{"a", "b", "c", "d"} {
		write(key, subject, "render-"+key)
	}
	write("b", "credential", "customer-b")
	d := st.(state.ObjectDeletionStore)
	in := deletionCaptureInput(b)
	in.Key = "c"
	j, _, err := d.BeginObjectDeletion(ctx, in, accountingPolicy())
	if err != nil {
		t.Fatal(err)
	}
	if j, err = d.DispatchObjectDeletion(ctx, j.ID, j.Token, "", nil); err != nil {
		t.Fatal(err)
	}
	j.State, j.LastErrorCode = "completed", ""
	if _, err := d.FinishObjectDeletion(ctx, j); err != nil {
		t.Fatal(err)
	}
	receipts := st.(state.ObjectDeriveReceiptReader)
	got, err := receipts.ListObjectDeriveReceipts(ctx, b.AccountID, b.ID, subject, "", 10)
	if err != nil || len(got) != 2 || got[0] != (state.ObjectDeriveReceipt{Key: "a", ETag: "render-a"}) || got[1].Key != "d" {
		t.Fatalf("receipts = %+v %v, want a and d", got, err)
	}
	if got, err = receipts.ListObjectDeriveReceipts(ctx, b.AccountID, b.ID, subject, "", 1); err != nil || len(got) != 1 || got[0].Key != "a" {
		t.Fatalf("first page = %+v %v", got, err)
	}
	if got, err = receipts.ListObjectDeriveReceipts(ctx, b.AccountID, b.ID, subject, "a", 1); err != nil || len(got) != 1 || got[0].Key != "d" {
		t.Fatalf("page after a = %+v %v", got, err)
	}
	if got, err = receipts.ListObjectDeriveReceipts(ctx, uuid.NewString(), b.ID, subject, "", 10); err != nil || len(got) != 0 {
		t.Fatalf("foreign account = %+v %v", got, err)
	}
}

func objectDeriveRulesSuite(t *testing.T, base state.Store) {
	t.Helper()
	ctx := context.Background()
	buckets := base.(state.ObjectBucketStore)
	rules := base.(state.ObjectDeriveRuleStore)
	acct, err := base.CreateAccount(ctx, "derive-"+uuid.NewString()+"@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := base.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "derive-" + uuid.NewString()[:8], Type: state.AppTypeApp, RAMMB: 512, MaxConcurrency: 5, IdleTimeoutS: 60})
	if err != nil {
		t.Fatal(err)
	}
	id := uuid.NewString()
	bucket, err := buckets.ReserveObjectBucket(ctx, state.ObjectBucket{
		ID: id, AccountID: acct.ID, AppID: app.ID, Name: "media", Scope: "default",
		Region: "us-east-1", BackendID: "external", BackendFingerprint: strings.Repeat("a", 64),
		PhysicalName: "gregale-" + strings.ReplaceAll(id, "-", ""), PublicRead: true, ServeAt: "/img",
	}, api.DefaultObjectBucketsPerApp)
	if err != nil {
		t.Fatal(err)
	}
	rule := func(name, pattern string) state.ObjectDeriveRule {
		return state.ObjectDeriveRule{ID: uuid.NewString(), Name: name, Pattern: pattern, Route: "/r", Source: "{key}",
			Values: map[string][]string{"w": {"100"}}, MaxBytes: 1024, Enabled: true}
	}

	got, err := rules.ReplaceObjectDeriveRules(ctx, acct.ID, app.ID, bucket.ID, api.ObjectDeriveManagedByAPI, []state.ObjectDeriveRule{rule("thumbs", "w{w}/{key...}")})
	if err != nil || len(got) != 1 || got[0].ManagedBy != "api" || got[0].Values["w"][0] != "100" || got[0].Source != "{key}" {
		t.Fatalf("api replace = %+v %v", got, err)
	}
	thumbsID := got[0].ID
	// The edge renders a bucket's rules only while the plan runs app code.
	edge := base.(state.ObjectDeriveRenderRuleReader)
	if renderable, err := edge.ListRenderableObjectDeriveRules(ctx, acct.ID, app.ID, bucket.ID); err != nil || len(renderable) != 1 || renderable[0].Name != "thumbs" {
		t.Fatalf("renderable on pro = %+v %v", renderable, err)
	}
	if err := base.UpdateAccountPlan(ctx, acct.ID, api.PlanFree); err != nil {
		t.Fatal(err)
	}
	if renderable, err := edge.ListRenderableObjectDeriveRules(ctx, acct.ID, app.ID, bucket.ID); err != nil || len(renderable) != 0 {
		t.Fatalf("renderable on free = %+v %v", renderable, err)
	}
	if err := base.UpdateAccountPlan(ctx, acct.ID, api.PlanPro); err != nil {
		t.Fatal(err)
	}
	got, err = rules.ReplaceObjectDeriveRules(ctx, acct.ID, app.ID, bucket.ID, api.ObjectDeriveManagedByManifest, []state.ObjectDeriveRule{rule("webp", "{key...}.webp")})
	if err != nil || len(got) != 2 {
		t.Fatalf("manifest replace kept the api rule? %+v %v", got, err)
	}
	if _, err := rules.ReplaceObjectDeriveRules(ctx, acct.ID, app.ID, bucket.ID, api.ObjectDeriveManagedByManifest, []state.ObjectDeriveRule{rule("thumbs", "x/{key...}")}); !errors.Is(err, state.ErrObjectDeriveRuleClash) {
		t.Fatalf("manifest naming the api rule = %v, want clash", err)
	}
	// Replacing a rule by name keeps its ID: purge finds renders by it.
	changed := rule("thumbs", "w{w}/v2/{key...}")
	got, err = rules.ReplaceObjectDeriveRules(ctx, acct.ID, app.ID, bucket.ID, api.ObjectDeriveManagedByAPI, []state.ObjectDeriveRule{changed})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range got {
		if r.Name == "thumbs" && (r.ID != thumbsID || r.Pattern != "w{w}/v2/{key...}") {
			t.Fatalf("replaced rule = %+v, want ID %s", r, thumbsID)
		}
	}
	many := make([]state.ObjectDeriveRule, api.MaxObjectDeriveRulesPerBucket)
	for i := range many {
		many[i] = rule("r"+uuid.NewString()[:6], "p"+uuid.NewString()[:6]+"/{key...}")
	}
	if _, err := rules.ReplaceObjectDeriveRules(ctx, acct.ID, app.ID, bucket.ID, api.ObjectDeriveManagedByAPI, many); !errors.Is(err, state.ErrObjectDeriveRuleLimit) {
		t.Fatalf("21 rules in all = %v, want the limit", err)
	}
	if got, err = rules.ReplaceObjectDeriveRules(ctx, acct.ID, app.ID, bucket.ID, api.ObjectDeriveManagedByAPI, []state.ObjectDeriveRule{}); err != nil || len(got) != 1 || got[0].Name != "webp" {
		t.Fatalf("clearing api rules = %+v %v", got, err)
	}
	if err := rules.DeleteObjectDeriveRule(ctx, acct.ID, app.ID, bucket.ID, "webp"); err != nil {
		t.Fatal(err)
	}
	if err := rules.DeleteObjectDeriveRule(ctx, acct.ID, app.ID, bucket.ID, "webp"); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("second delete = %v", err)
	}
	if listed, err := rules.ListObjectDeriveRules(ctx, acct.ID, app.ID, bucket.ID); err != nil || len(listed) != 0 {
		t.Fatalf("list = %+v %v", listed, err)
	}
	if _, err := rules.ReplaceObjectDeriveRules(ctx, acct.ID, app.ID, uuid.NewString(), api.ObjectDeriveManagedByAPI, nil); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("unknown bucket = %v", err)
	}
}
