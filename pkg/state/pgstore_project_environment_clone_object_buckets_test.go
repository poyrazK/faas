//go:build !no_pg

// adr: 590
package state_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestPgCloneBucketReservationUsesFrozenCatalogueAndWorker(t *testing.T) {
	s, _, _ := pgWithPool(t)
	cloneBucketReservationContract(t, s)
}

func TestPgCloneBucketReservationRejectsForeignTarget(t *testing.T) {
	s, _, _ := pgWithPool(t)
	cloneBucketForeignTargetContract(t, s)
}

// adr: 1139
func TestPgDurableCloneCapturesProjectSecrets(t *testing.T) {
	s, _, _ := pgWithPool(t)
	durableCloneCapturesProjectSecrets(t, s)
}

// A pending versioning change fences a bucket's deletion, so a clone target
// that waits for one can be neither copied into nor undone. A target started
// versioned has nothing pending.
//
// adr: 20261103160000
func TestPgCloneTargetStartedVersionedCanBeDeleted(t *testing.T) {
	for _, started := range []bool{true, false} {
		s, _, _ := pgWithPool(t)
		ctx := t.Context()
		must := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		account, project, app, _ := cloneBindingFixture(t, s)
		source := cloneBindingBucket(t, s, account, app, "assets", "production", true)
		lease, err := s.ClaimNextProjectEnvironmentClone(ctx, uuid.NewString(), time.Minute)
		must(err)
		_, err = s.CaptureProjectEnvironmentCloneWorkloads(ctx, account.ID, project.ID, lease.Operation.ID, lease.Operation.Revision)
		must(err)
		target, _, err := s.ReserveProjectEnvironmentCloneObjectBucket(ctx, lease, app.ID, source.ID, 10)
		must(err)
		_, err = s.ClaimObjectBucket(ctx, account.ID, app.ID, target.ID, "create", "provisioning")
		must(err)
		if started {
			if ok, err := s.StartObjectBucketVersionedAccounting(ctx, account.ID, target.ID); err != nil || !ok {
				t.Fatalf("clone target did not start versioned: %v, %v", ok, err)
			}
		}
		must(s.FinishObjectBucket(ctx, target.ID, "create", "ready"))
		v, err := s.RequestObjectBucketVersioning(ctx, account.ID, app.ID, target.ID, "Enabled")
		must(err)
		if (v.State == "ready") != started {
			t.Fatalf("started versioned %v, versioning = %+v", started, v)
		}
		_, err = s.ClaimObjectBucket(ctx, account.ID, app.ID, target.ID, "undo", "deleting")
		if started && err != nil || !started && !errors.Is(err, state.ErrConflict) {
			t.Fatalf("started versioned %v, delete = %v", started, err)
		}
	}
}
