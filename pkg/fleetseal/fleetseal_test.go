package fleetseal

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/internalsvc"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/state"
)

type fakeStore struct {
	cluster state.ClusterSigningKey
	secrets []state.AppSecret
	probe   state.FleetSealProbe
	// concurrentCreate, when set, is installed as the row just before this
	// store's create call, as if another migration won the insert race.
	concurrentCreate *state.ClusterSigningKey
	creates          int
}

func (s *fakeStore) LoadClusterSigningKey(context.Context) (state.ClusterSigningKey, error) {
	if s.cluster.KeyID == "" {
		return state.ClusterSigningKey{}, state.ErrNotFound
	}
	return s.cluster, nil
}
func (s *fakeStore) CreateClusterSigningKeyIfAbsent(_ context.Context, k state.ClusterSigningKey) (bool, error) {
	s.creates++
	if s.concurrentCreate != nil {
		s.cluster = *s.concurrentCreate
		s.concurrentCreate = nil
	}
	if s.cluster.KeyID != "" {
		return false, nil
	}
	k.ID = 1
	s.cluster = k
	return true, nil
}
func (s *fakeStore) ResealClusterSigningKey(_ context.Context, _ string, old, sealed []byte) error {
	s.cluster.SealedBlob = append([]byte(nil), sealed...)
	return nil
}
func (s *fakeStore) ListAppSecretsForRekey(_ context.Context, _ int, cursor string) ([]state.AppSecret, error) {
	if cursor != "" {
		return nil, nil
	}
	return append([]state.AppSecret(nil), s.secrets...), nil
}
func (s *fakeStore) ResealAppSecretForFleet(_ context.Context, row state.AppSecret, recipient string, sealed []byte) error {
	for i := range s.secrets {
		if s.secrets[i].AppID == row.AppID && s.secrets[i].Scope == row.Scope && s.secrets[i].Key == row.Key {
			s.secrets[i].Kid = recipient
			s.secrets[i].Ciphertext = append([]byte(nil), sealed...)
		}
	}
	return nil
}
func (s *fakeStore) LoadFleetSealProbe(context.Context) (state.FleetSealProbe, error) {
	return s.probe, nil
}
func (s *fakeStore) UpsertFleetSealProbe(_ context.Context, recipient string, sealed []byte) error {
	s.probe = state.FleetSealProbe{Recipient: recipient, SealedBlob: append([]byte(nil), sealed...), UpdatedAt: time.Now()}
	return nil
}

func TestMigrateAndVerifyAcrossTwelveUniqueHosts(t *testing.T) {
	legacy, _ := agekey.GenerateClassicIdentity()
	fleet, _ := agekey.GenerateClassicIdentity()
	privatePEM, publicPEM, kid := signingKey(t)
	clusterBlob, err := secretbox.SealBytes(legacy.Recipient(), "internal_svc", privatePEM, 4096)
	if err != nil {
		t.Fatal(err)
	}
	appBlob, err := secretbox.SealOne(legacy.Recipient(), "DATABASE_URL", "postgres://fixture", 1024)
	if err != nil {
		t.Fatal(err)
	}
	store := &fakeStore{
		cluster: state.ClusterSigningKey{ID: 1, KeyID: kid, PublicKeyPEM: string(publicPEM), SealedBlob: clusterBlob},
		secrets: []state.AppSecret{{AccountID: "a", AppID: "b", Scope: state.DefaultEnvScope, Key: "DATABASE_URL", Kid: legacy.Recipient().String(), Ciphertext: appBlob}},
	}
	report, err := Migrate(context.Background(), store, fleet, []*agekey.Identity{legacy}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if report.SecretsResealed != 1 || !report.ProbeWritten || report.ClusterKID != kid {
		t.Fatalf("unexpected report: %+v", report)
	}
	if _, _, err := secretbox.OpenBytes(legacy, store.cluster.SealedBlob); err == nil {
		t.Fatal("cluster key still opens with legacy-only identity")
	}
	if _, err := secretbox.Open(legacy, store.secrets[0].Ciphertext); err == nil {
		t.Fatal("customer secret still opens with legacy-only identity")
	}

	seenHosts := map[string]struct{}{}
	for i := 0; i < 12; i++ {
		host, _ := agekey.GenerateClassicIdentity()
		seenHosts[host.Recipient().String()] = struct{}{}
		verified, err := Verify(context.Background(), store, fleet, host, nil)
		if err != nil {
			t.Fatalf("node %d: %v", i, err)
		}
		if !verified.Ready || !verified.ProbeOK || !verified.JWTRoundTripOK || verified.ClusterKID != kid {
			t.Fatalf("node %d: %+v", i, verified)
		}
	}
	if len(seenHosts) != 12 {
		t.Fatalf("unique per-host identities=%d, want 12", len(seenHosts))
	}
}

// TestMigrateLeavesRowsOfOtherSealDomains pins ADR 20261022111812: a row
// re-sealed to a seal domain (runtime) is not fleet material any more, and
// fleet-seal migrate leaves it alone instead of failing on it.
func TestMigrateLeavesRowsOfOtherSealDomains(t *testing.T) {
	legacy, _ := agekey.GenerateClassicIdentity()
	fleet, _ := agekey.GenerateClassicIdentity()
	runtime, _ := agekey.GenerateClassicIdentity()
	privatePEM, publicPEM, kid := signingKey(t)
	clusterBlob, err := secretbox.SealBytes(fleet.Recipient(), "internal_svc", privatePEM, 4096)
	if err != nil {
		t.Fatal(err)
	}
	domainBlob, err := secretbox.SealOne(runtime.Recipient(), "API_KEY", "sk-domain", 1024)
	if err != nil {
		t.Fatal(err)
	}
	store := &fakeStore{
		cluster: state.ClusterSigningKey{ID: 1, KeyID: kid, PublicKeyPEM: string(publicPEM), SealedBlob: clusterBlob},
		secrets: []state.AppSecret{{AccountID: "a", AppID: "b", Scope: state.DefaultEnvScope, Key: "API_KEY", Kid: runtime.Recipient().String(), Ciphertext: domainBlob}},
	}
	report, err := Migrate(context.Background(), store, fleet, []*agekey.Identity{legacy}, nil)
	if err != nil {
		t.Fatalf("migrate failed on a seal-domain row: %v", err)
	}
	if report.SecretsInOtherDomains != 1 || report.SecretsResealed != 0 {
		t.Fatalf("report = %+v; want the domain row skipped", report)
	}
	if env, err := secretbox.Open(runtime, store.secrets[0].Ciphertext); err != nil || env["API_KEY"] != "sk-domain" {
		t.Fatalf("domain row changed: %v, %v", env, err)
	}
}

func TestVerifyRejectsHostIdentityEqualToFleet(t *testing.T) {
	fleet, _ := agekey.GenerateClassicIdentity()
	if _, err := Verify(context.Background(), &fakeStore{}, fleet, fleet, nil); err == nil {
		t.Fatal("expected replaced host identity to fail")
	}
}

func TestMigrateNormalizesLegacyNamespaceAlreadySealedToFleet(t *testing.T) {
	fleet, _ := agekey.GenerateClassicIdentity()
	host, _ := agekey.GenerateClassicIdentity()
	privatePEM, publicPEM, kid := signingKey(t)
	clusterBlob, err := secretbox.SealBytes(fleet.Recipient(), "cluster_svc", privatePEM, 4096)
	if err != nil {
		t.Fatal(err)
	}
	store := &fakeStore{cluster: state.ClusterSigningKey{
		ID:           1,
		KeyID:        kid,
		PublicKeyPEM: string(publicPEM),
		SealedBlob:   clusterBlob,
	}}
	if _, err := Migrate(context.Background(), store, fleet, nil, nil); err != nil {
		t.Fatal(err)
	}
	verified, err := Verify(context.Background(), store, fleet, host, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !verified.Ready || !verified.ProbeOK || !verified.JWTRoundTripOK {
		t.Fatalf("unexpected verification report: %+v", verified)
	}
}

func signingKey(t *testing.T) ([]byte, []byte, string) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	privateDER, _ := x509.MarshalPKCS8PrivateKey(priv)
	publicDER, _ := x509.MarshalPKIXPublicKey(pub)
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privateDER}),
		pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: publicDER}),
		internalsvc.KidFromPub(pub)
}

// A new fleet has no cluster signing key: ADR-125's cluster-init step was
// never built, so cd-controlplane's fleet-seal migrate failed on the first
// from-scratch control plane with "load cluster key: state: not found".
// Migrate now creates the key, sealed only to the fleet recipient, and every
// host verifies against it.
func TestMigrateCreatesClusterKeyForNewFleet(t *testing.T) {
	fleet, _ := agekey.GenerateClassicIdentity()
	other, _ := agekey.GenerateClassicIdentity()
	store := &fakeStore{}
	report, err := Migrate(context.Background(), store, fleet, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !report.ClusterKeyCreated || report.ClusterKID == "" || report.ClusterKID != store.cluster.KeyID || store.creates != 1 {
		t.Fatalf("report=%+v creates=%d row=%s", report, store.creates, store.cluster.KeyID)
	}
	ns, plaintext, err := secretbox.OpenBytes(fleet, store.cluster.SealedBlob)
	if err != nil || ns != "internal_svc" {
		t.Fatalf("cluster key does not open with the fleet identity in internal_svc: ns=%q err=%v", ns, err)
	}
	if _, _, err := parseAndMatchClusterKey(plaintext, store.cluster.PublicKeyPEM, store.cluster.KeyID); err != nil {
		t.Fatalf("created row is not self-consistent: %v", err)
	}
	if _, _, err := secretbox.OpenBytes(other, store.cluster.SealedBlob); err == nil {
		t.Fatal("cluster key opens with an unrelated identity")
	}
	for i := 0; i < 3; i++ {
		host, _ := agekey.GenerateClassicIdentity()
		verified, err := Verify(context.Background(), store, fleet, host, nil)
		if err != nil || !verified.Ready || !verified.JWTRoundTripOK {
			t.Fatalf("host %d: %+v, %v", i, verified, err)
		}
	}

	again, err := Migrate(context.Background(), store, fleet, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if again.ClusterKeyCreated || again.ClusterKID != report.ClusterKID || store.creates != 1 {
		t.Fatalf("second migrate must keep the key: %+v creates=%d", again, store.creates)
	}
}

// Two first-time migrations can race. The loser must adopt the winner's key
// instead of overwriting it.
func TestMigrateAdoptsConcurrentlyCreatedClusterKey(t *testing.T) {
	fleet, _ := agekey.GenerateClassicIdentity()
	privatePEM, publicPEM, kid := signingKey(t)
	blob, err := secretbox.SealBytes(fleet.Recipient(), "internal_svc", privatePEM, 4096)
	if err != nil {
		t.Fatal(err)
	}
	winner := state.ClusterSigningKey{ID: 1, KeyID: kid, PublicKeyPEM: string(publicPEM), SealedBlob: blob}
	store := &fakeStore{concurrentCreate: &winner}
	report, err := Migrate(context.Background(), store, fleet, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if report.ClusterKeyCreated || report.ClusterKID != kid || store.cluster.KeyID != kid {
		t.Fatalf("loser did not adopt the winner's key: %+v row=%s", report, store.cluster.KeyID)
	}
}

// TestControlSealedClusterKey pins ADR 20261022111812's control domain: once
// the cluster key is sealed to the control identity alone, fleet-seal migrate
// leaves it there instead of re-sealing it to fleet, and verify proves the
// shared-kid round trip with the control identity; a node without it fails.
func TestControlSealedClusterKey(t *testing.T) {
	fleet, _ := agekey.GenerateClassicIdentity()
	control, _ := agekey.GenerateClassicIdentity()
	privatePEM, publicPEM, kid := signingKey(t)
	blob, err := secretbox.SealBytes(control.Recipient(), "internal_svc", privatePEM, 4096)
	if err != nil {
		t.Fatal(err)
	}
	store := &fakeStore{cluster: state.ClusterSigningKey{ID: 1, KeyID: kid, PublicKeyPEM: string(publicPEM), SealedBlob: blob}}
	if _, err := Migrate(context.Background(), store, fleet, nil, nil); err == nil {
		t.Fatal("migrate without the control identity passed over a key it cannot open")
	}
	report, err := Migrate(context.Background(), store, fleet, nil, []*agekey.Identity{control})
	if err != nil {
		t.Fatal(err)
	}
	if report.ClusterKeySealedTo != "control" || !bytes.Equal(store.cluster.SealedBlob, blob) {
		t.Fatalf("report %+v; the control-sealed key was re-sealed", report)
	}
	host, _ := agekey.GenerateClassicIdentity()
	verified, err := Verify(context.Background(), store, fleet, host, []*agekey.Identity{control})
	if err != nil || !verified.Ready || !verified.JWTRoundTripOK || verified.ClusterKeySealedTo != "control" {
		t.Fatalf("verify with the control identity = %+v, %v", verified, err)
	}
	if _, err := Verify(context.Background(), store, fleet, host, nil); err == nil {
		t.Fatal("verify passed on a node without the control identity")
	}
}

// TestVerifyWithoutTheFleetIdentity pins the retired fleet key on compute
// nodes (ADR 20261022111812): with no fleet identity, verify proves the
// cluster key with the control identity alone and refuses without one.
func TestVerifyWithoutTheFleetIdentity(t *testing.T) {
	control, _ := agekey.GenerateClassicIdentity()
	privatePEM, publicPEM, kid := signingKey(t)
	blob, err := secretbox.SealBytes(control.Recipient(), "internal_svc", privatePEM, 4096)
	if err != nil {
		t.Fatal(err)
	}
	store := &fakeStore{cluster: state.ClusterSigningKey{ID: 1, KeyID: kid, PublicKeyPEM: string(publicPEM), SealedBlob: blob}}
	host, _ := agekey.GenerateClassicIdentity()
	report, err := Verify(context.Background(), store, nil, host, []*agekey.Identity{control})
	if err != nil || !report.Ready || !report.FleetRetired || report.ProbeOK || report.ClusterKID != kid || report.FleetRecipient != "" {
		t.Fatalf("retired verify = %+v, %v", report, err)
	}
	if _, err := Verify(context.Background(), store, nil, host, nil); err == nil {
		t.Fatal("retired verify passed without the control identity")
	}
	other, _ := agekey.GenerateClassicIdentity()
	if _, err := Verify(context.Background(), store, nil, host, []*agekey.Identity{other}); err == nil {
		t.Fatal("retired verify passed with a control identity that does not open the cluster key")
	}
}
