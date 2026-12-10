//go:build !no_pg

// adr: 590
package apidserver_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/runtimeconfig"
	"github.com/onebox-faas/faas/pkg/state"
)

// ADR-20261208152756 amendment 1, ADR-20261210085843 amendment 3: a full
// environment clone of a workload that holds a keyless bucket binding runs
// end to end (admission, capture, object copy, credentials, publication)
// and the stage's copy is keyless. Its bucket is the clone's own, its
// variables are the keyless set with the AWS SDK defaults, and no access key
// variable reaches the stage.
func TestPGFullCloneCopiesKeylessBindingKeyless(t *testing.T) {
	f := apidserver.NewKeylessCloneSourceFixture(t)
	*(*f.Srv()).CloneDataPointSettle() = 0
	d := fullCloneFixture{t: t, f: f, acct: *f.Account(), project: *f.Project()}
	ctx := t.Context()
	store := *d.f.Store()
	app := (*f.Apps())[0]

	d.open(runtimeconfig.KeyFullEnvironmentClones, fullCloneAdmissionKey)
	op := d.admitted("stage", "keyless")
	current := d.step(op.OperationID)
	for range 20 {
		if current.Status == state.CloneOperationReady || current.Status == state.CloneOperationFailed || current.Status == state.CloneOperationCompensated {
			break
		}
		current = d.step(op.OperationID)
	}
	if current.Status != state.CloneOperationReady || current.ErrorCode != "" {
		t.Fatalf("the keyless clone did not finish ready: status %s, error %q, resources %+v", current.Status, current.ErrorCode, current.Resources)
	}

	buckets, err := store.ListObjectBuckets(ctx, d.acct.ID, app.ID)
	if err != nil {
		t.Fatal(err)
	}
	var source, copied state.ObjectBucket
	for _, b := range buckets {
		switch b.Scope {
		case "production":
			source = b
		case "stage":
			copied = b
		}
	}
	if source.ID == "" || copied.ID == "" || copied.ID == source.ID || copied.PhysicalName == source.PhysicalName {
		t.Fatalf("the stage has no bucket of its own: %+v", buckets)
	}
	credentials, err := store.ListObjectS3Credentials(ctx, d.acct.ID, copied.ID)
	if err != nil {
		t.Fatal(err)
	}
	var binding state.ObjectS3Credential
	for _, c := range credentials {
		if c.ManagedAppID == app.ID && c.ManagedScope == "stage" && c.Status == "active" {
			binding = c
		}
	}
	if binding.ID == "" || !binding.Keyless || binding.ManagedPrefix != "FILES" || binding.Permission != "read_write" {
		t.Fatalf("the stage's binding is not a keyless copy: %+v (all: %+v)", binding, credentials)
	}

	secrets, err := store.ListAppSecretsInScope(ctx, d.acct.ID, app.ID, "stage")
	if err != nil {
		t.Fatal(err)
	}
	keys := make([]string, 0, len(secrets))
	for _, s := range secrets {
		keys = append(keys, s.Key)
	}
	for _, suffix := range api.ObjectStorageKeylessBindingSuffixes {
		if !slices.Contains(keys, "FILES"+suffix) {
			t.Errorf("the stage lacks keyless variable FILES%s: %v", suffix, keys)
		}
	}
	for _, key := range api.ObjectStorageKeylessAWSDefaults {
		if !slices.Contains(keys, key) {
			t.Errorf("the stage lacks AWS SDK default %s: %v", key, keys)
		}
	}
	for _, key := range keys {
		if strings.HasSuffix(key, "_ACCESS_KEY_ID") || strings.HasSuffix(key, "_SECRET_ACCESS_KEY") {
			t.Errorf("a stored key variable reached the stage: %s", key)
		}
	}
}
