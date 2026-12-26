package main

import (
	"context"
	"testing"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/sealdomain"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/state"
)

// During a domain key rotation a reader stages the new identity as
// <domain>.age and the old one as <domain>.age.previous. verify --publish
// moves the probe to the new identity only for a node that proves it held
// the old one: its previous identity names the probe's recipient and opens
// it. A node with an unrelated previous identity, or none, leaves it.
func TestSealDomainProbeMovesToTheNewIdentityOnRotationPostgres(t *testing.T) {
	pool := pgtest.OpenMigrated(t)
	ctx := context.Background()
	if err := db.MigrateUp(ctx, pool); err != nil {
		t.Fatal(err)
	}
	store := state.NewPgStore(pool)
	newID := func() *agekey.Identity {
		id, err := agekey.GenerateClassicIdentity()
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	old, current, stranger := newID(), newID(), newID()
	blob, err := sealdomain.SealProbe(sealdomain.Delivery, old.Recipient())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertSealDomainProbe(ctx, string(sealdomain.Delivery), old.Recipient().String(), blob); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	previousPath := sealdomain.IdentityPath(dir, sealdomain.Delivery) + ".previous"
	rotate := func() bool {
		t.Helper()
		probe, err := store.LoadSealDomainProbe(ctx, string(sealdomain.Delivery))
		if err != nil {
			t.Fatal(err)
		}
		moved, err := rotateSealDomainProbe(ctx, store, sealdomain.Delivery, dir, current, probe)
		if err != nil {
			t.Fatal(err)
		}
		return moved
	}

	if rotate() {
		t.Fatal("a node without a previous identity moved the probe")
	}
	if err := secretbox.WriteHostKeyAtPath(previousPath, stranger); err != nil {
		t.Fatal(err)
	}
	if rotate() {
		t.Fatal("a node whose previous identity is not the probe's recipient moved the probe")
	}
	if err := secretbox.WriteHostKeyAtPath(previousPath, old); err != nil {
		t.Fatal(err)
	}
	if !rotate() {
		t.Fatal("the probe did not move to the new identity")
	}
	probe, err := store.LoadSealDomainProbe(ctx, string(sealdomain.Delivery))
	if err != nil {
		t.Fatal(err)
	}
	if probe.Recipient != current.Recipient().String() || sealdomain.OpenProbe(sealdomain.Delivery, []*agekey.Identity{current}, probe.SealedBlob) != nil {
		t.Fatalf("probe after rotation = recipient %s; want it sealed to the new identity %s", probe.Recipient, current.Recipient())
	}
	if rotate() {
		t.Fatal("a probe already on the new identity moved again")
	}
}

// A domain with a classical probe moves to a hybrid key by rotation
// (ADR-20261203090749 §2): only a node that stages the classical identity
// as <domain>.age.previous, and opens the classical probe with it, may
// publish the first hybrid probe. The hybrid probe lives in its own row, so
// writers still sealing to the classical recipient keep verifying.
func TestSealDomainHybridProbeNeedsTheClassicalIdentityPostgres(t *testing.T) {
	pool := pgtest.OpenMigrated(t)
	ctx := context.Background()
	if err := db.MigrateUp(ctx, pool); err != nil {
		t.Fatal(err)
	}
	store := state.NewPgStore(pool)
	gen := func(kind agekey.Kind) *agekey.Identity {
		id, err := agekey.Generate(kind)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	old, stranger, hybrid, nextHybrid := gen(agekey.Classic), gen(agekey.Classic), gen(agekey.Hybrid), gen(agekey.Hybrid)
	d := sealdomain.Delivery
	publish := func(key string, id *agekey.Identity) {
		t.Helper()
		blob, err := sealdomain.SealProbe(d, id.Recipient())
		if err != nil {
			t.Fatal(err)
		}
		if err := store.UpsertSealDomainProbe(ctx, key, id.Recipient().String(), blob); err != nil {
			t.Fatal(err)
		}
	}
	publish(sealdomain.ProbeKey(d, agekey.Classic), old)
	dir := t.TempDir()
	previousPath := sealdomain.PreviousIdentityPath(dir, d)

	if err := mayPublishFirstProbeOfKind(ctx, store, d, dir, hybrid); err == nil {
		t.Fatal("a node without the classical identity may publish the hybrid probe")
	}
	if err := secretbox.WriteHostKeyAtPath(previousPath, stranger); err != nil {
		t.Fatal(err)
	}
	if err := mayPublishFirstProbeOfKind(ctx, store, d, dir, hybrid); err == nil {
		t.Fatal("a node with an unrelated previous identity may publish the hybrid probe")
	}
	if err := secretbox.WriteHostKeyAtPath(previousPath, old); err != nil {
		t.Fatal(err)
	}
	if err := mayPublishFirstProbeOfKind(ctx, store, d, dir, hybrid); err != nil {
		t.Fatalf("the node holding the classical identity: %v", err)
	}
	if err := mayPublishFirstProbeOfKind(ctx, store, sealdomain.Outbound, t.TempDir(), hybrid); err != nil {
		t.Fatalf("a domain with no probe at all: %v", err)
	}
	if err := mayPublishFirstProbeOfKind(ctx, store, d, t.TempDir(), stranger); err != nil {
		t.Fatalf("a classical identity: %v", err)
	}

	// A later hybrid-to-hybrid rotation moves the hybrid row only.
	publish(sealdomain.ProbeKey(d, agekey.Hybrid), hybrid)
	hybridDir := t.TempDir()
	if err := secretbox.WriteHostKeyAtPath(sealdomain.PreviousIdentityPath(hybridDir, d), hybrid); err != nil {
		t.Fatal(err)
	}
	probe, err := store.LoadSealDomainProbe(ctx, sealdomain.ProbeKey(d, agekey.Hybrid))
	if err != nil {
		t.Fatal(err)
	}
	moved, err := rotateSealDomainProbe(ctx, store, d, hybridDir, nextHybrid, probe)
	if err != nil || !moved {
		t.Fatalf("hybrid rotation moved = %v, %v", moved, err)
	}
	if probe, err = store.LoadSealDomainProbe(ctx, sealdomain.ProbeKey(d, agekey.Hybrid)); err != nil || probe.Recipient != nextHybrid.Recipient().String() {
		t.Fatalf("hybrid probe after rotation = %s, %v", probe.Recipient, err)
	}
	if classic, err := store.LoadSealDomainProbe(ctx, sealdomain.ProbeKey(d, agekey.Classic)); err != nil || classic.Recipient != old.Recipient().String() {
		t.Fatalf("the classical probe changed: %s, %v", classic.Recipient, err)
	}
}
