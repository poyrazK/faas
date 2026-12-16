//go:build !no_pg

// adr: 590
package apidserver_test

import (
	"errors"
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
// admission, capture, object copy and credential preparation, and the stage's
// copy is keyless: its bucket is the clone's own, its variables are the
// keyless set with the AWS SDK defaults, and no access key variable reaches
// the stage. Publication itself still waits at the independent bucket proof
// (ADR-590, ErrProjectEnvironmentCloneResourcePublicationProof) for keyed and
// keyless bindings alike, so the clone stops there, live dark.
func TestPGFullCloneCopiesKeylessBindingKeyless(t *testing.T) {
	f := apidserver.NewKeylessCloneSourceFixture(t)
	*(*f.Srv()).CloneDataPointSettle() = 0
	d := fullCloneFixture{t: t, f: f, acct: *f.Account(), project: *f.Project()}
	ctx := t.Context()
	store := *d.f.Store()
	app := (*f.Apps())[0]

	d.open(runtimeconfig.KeyFullEnvironmentClones, fullCloneAdmissionKey)
	op := d.admitted("stage", "keyless")
	var stepErr error
	for range 20 {
		if _, err := (*d.f.Pool()).Exec(ctx, "update project_environment_clone_operations set next_attempt_at=clock_timestamp() where id=$1 and lease_token is null", op.OperationID); err != nil {
			t.Fatal(err)
		}
		if stepErr = (*f.Srv()).ProcessNextProjectEnvironmentClone(ctx, store); errors.Is(stepErr, state.ErrProjectEnvironmentCloneResourcePublicationProof) {
			break
		}
	}
	current, err := store.ProjectEnvironmentCloneOperationByID(ctx, d.acct.ID, d.project.ID, op.OperationID)
	if err != nil {
		t.Fatal(err)
	}
	if !errors.Is(stepErr, state.ErrProjectEnvironmentCloneResourcePublicationProof) || current.Status != state.CloneOperationCopying || current.ErrorCode != "" {
		t.Fatalf("the keyless clone did not reach the bucket publication gate: last step %v, status %s, error %q, resources %+v", stepErr, current.Status, current.ErrorCode, current.Resources)
	}

	var copied state.ProjectEnvironmentCloneResource
	for _, r := range current.Resources {
		if r.Status != "ready" {
			t.Fatalf("resource not ready at the gate: %+v", r)
		}
		if r.Kind == "object_storage" {
			copied = r
		}
	}
	if copied.TargetID == "" || copied.TargetID == copied.SourceID {
		t.Fatalf("the stage has no bucket of its own: %+v", current.Resources)
	}
	credentials, err := store.ListObjectS3Credentials(ctx, d.acct.ID, copied.TargetID)
	if err != nil {
		t.Fatal(err)
	}
	var binding state.ObjectS3Credential
	for _, c := range credentials {
		if c.ManagedAppID == app.ID && c.ManagedScope == "stage" && c.Status != "revoked" {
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
