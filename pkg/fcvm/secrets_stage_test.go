// spec: §11 — G2 sealed secrets are unsealed on the host and staged only into
// the owning guest at wake time.
// Tests for the G2 secrets-staging path: cold-wake + restore both unseal
// the per-app sealed entries, merge them into a single envelope, marshal
// back to canonical JSON, and pass it to the VMM's StageSecretsEnv method.
// Failure modes covered:
//
//   - empty SealedEnvEntries ⇒ no StageSecretsEnv call (no-op)
//   - non-empty entries ⇒ StageSecretsEnv receives the unsealed JSON, NOT
//     the ciphertext
//   - missing host identity ⇒ wake fails fast with ErrNoHostKey; this is
//     the security-critical branch — silently dropping the blob would
//     leave the guest without secrets while the scheduler thinks the
//     wake succeeded
//   - tamper with ciphertext ⇒ Open fails and the wake fails; the
//     Manager refuses to boot a half-secure VM
//   - stageSecretsErr ⇒ the deferred cleanup path runs (no live instance
//     is registered)
//   - multiple per-key entries ⇒ merged into one envelope, last write
//     wins on key collision
package fcvm

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/secretbox"
)

// newIdentity returns a freshly generated X25519 identity. Each test
// gets its own — pairs created here are NOT used in production.
func newIdentity(t *testing.T) *agekey.Identity {
	t.Helper()
	id, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func sealEnv(t *testing.T, id *agekey.Identity, env secretbox.Envelope) []byte {
	t.Helper()
	blob, err := secretbox.Seal(id.Recipient(), env)
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	return blob
}

// entriesFromBlob packages a single sealed blob into a one-element
// SealedEnvEntries slice — the shape schedd ships for an app with one
// secret. Tests that exercise merging build their own slices directly.
func entriesFromBlob(blob []byte) []SealedEnvEntry {
	return []SealedEnvEntry{{Key: "PRIMARY", Ciphertext: blob}}
}

func TestWake_EmptySealedEnv_NoStageCall(t *testing.T) {
	// Manager.Wake with no SealedEnvEntries should proceed through
	// bringUp without ever invoking StageSecretsEnv. The VMM stub records
	// any stage calls so we can assert none happened.
	vmm := &fakeVMM{}
	m := newTestManager(&fakeRunner{}, vmm)

	cb := req("no-secrets")
	inst, err := m.ColdBoot(context.Background(), cb)
	if err != nil {
		t.Fatalf("ColdBoot: %v", err)
	}
	if got := len(vmm.stagedSecrets); got != 0 {
		t.Errorf("StageSecretsEnv called %d times, want 0", got)
	}
	if inst == nil {
		t.Errorf("instance not returned")
	}
}

func TestWake_StageRoundTrip_UnsealsBeforeWrite(t *testing.T) {
	// StageSecretsEnv MUST receive the unsealed JSON, not the ciphertext.
	// This is what protects against a regression that ships the wrong
	// shape: the guest-init reader expects a JSON envelope, and feeding
	// it ciphertext would propagate a hard parse failure at every wake.
	id := newIdentity(t)
	env := secretbox.Envelope{"STRIPE_KEY": "sk_live_xyz", "DB_URL": "postgres://x"}
	blob := sealEnv(t, id, env)

	vmm := &fakeVMM{}
	m := newTestManager(&fakeRunner{}, vmm)
	m.SetHostIdentity(id)

	cb := req("stage-rt")
	cb.SealedEnvEntries = entriesFromBlob(blob)

	if _, err := m.ColdBoot(context.Background(), cb); err != nil {
		t.Fatalf("ColdBoot: %v", err)
	}
	if got := len(vmm.stagedSecrets); got != 1 {
		t.Fatalf("StageSecretsEnv called %d times, want 1", got)
	}
	got := vmm.stagedSecrets[0].blob

	if strings.Contains(string(got), "AGE-") {
		t.Errorf("ciphertext leaked into the JSON blob fed to guest (AGE marker present): %q", got)
	}

	// Decode the JSON envelope to confirm shape.
	var open secretbox.Envelope
	if err := json.Unmarshal(got, &open); err != nil {
		t.Fatalf("stage blob not valid JSON envelope: %v (blob=%q)", err, got)
	}
	if open["STRIPE_KEY"] != "sk_live_xyz" || open["DB_URL"] != "postgres://x" {
		t.Errorf("secrets.env shape wrong: %+v", open)
	}
}

func TestWake_SidecarEnv_UnsealsIntoInstanceLayer(t *testing.T) {
	// Sidecar env is sealed per value in apid. Manager.Wake must open it
	// with the host identity and hand only a JSON map to the VMM's
	// instance-scoped staging hook; the ciphertext must not be persisted in
	// the shared sidecar artifact or passed into guest-init.
	id := newIdentity(t)
	ciphertext, err := secretbox.SealBytes(id.Recipient(), "sidecar_env", []byte("token-value"), 4096)
	if err != nil {
		t.Fatal(err)
	}
	secretCiphertext := sealEnv(t, id, secretbox.Envelope{"DATABASE_URL": "postgres://private"})
	vmm := &fakeVMM{}
	m := newTestManager(&fakeRunner{}, vmm)
	m.SetHostIdentity(id)

	cb := req("sidecar-env")
	cb.Sidecars = []WorkloadSpec{{
		Name:          "metrics",
		Type:          "sidecar",
		StorageKey:    "/sidecar.ext4",
		DriveID:       "layer-sidecar-0",
		Essential:     true,
		SealedEnv:     []SealedEnvEntry{{Key: "TOKEN", Ciphertext: ciphertext}},
		SealedSecrets: []SealedEnvEntry{{Key: "DATABASE_URL", Ciphertext: secretCiphertext}},
	}}
	if _, err := m.ColdBoot(context.Background(), cb); err != nil {
		t.Fatalf("ColdBoot: %v", err)
	}
	if got := len(vmm.stagedWorkloadEnvs); got != 1 {
		t.Fatalf("StageWorkloadEnv called %d times, want 1", got)
	}
	entry := vmm.stagedWorkloadEnvs[0]
	if entry.workloadName != "metrics" {
		t.Fatalf("workload name = %q, want metrics", entry.workloadName)
	}
	var env map[string]string
	if err := json.Unmarshal(entry.blob, &env); err != nil {
		t.Fatalf("staged sidecar env is not JSON: %v", err)
	}
	if env["TOKEN"] != "token-value" || env["DATABASE_URL"] != "postgres://private" {
		t.Errorf("sidecar env = %#v, want direct TOKEN and explicitly granted DATABASE_URL", env)
	}
	if strings.Contains(string(entry.blob), "AGE-") {
		t.Errorf("sidecar ciphertext leaked into staged env: %q", entry.blob)
	}
}

func TestWake_SidecarEnv_NoHostIdentity(t *testing.T) {
	id := newIdentity(t)
	ciphertext, err := secretbox.SealBytes(id.Recipient(), "sidecar_env", []byte("secret"), 4096)
	if err != nil {
		t.Fatal(err)
	}
	vmm := &fakeVMM{}
	m := newTestManager(&fakeRunner{}, vmm)

	cb := req("sidecar-no-key")
	cb.Sidecars = []WorkloadSpec{{
		Name:      "metrics",
		Type:      "sidecar",
		DriveID:   "layer-sidecar-0",
		SealedEnv: []SealedEnvEntry{{Key: "TOKEN", Ciphertext: ciphertext}},
	}}
	_, err = m.ColdBoot(context.Background(), cb)
	if err == nil {
		t.Fatal("ColdBoot accepted sidecar env without host key")
	}
	if !errors.Is(err, ErrNoHostKey) {
		t.Errorf("err = %v, want ErrNoHostKey in chain", err)
	}
	if len(vmm.stagedWorkloadEnvs) != 0 {
		t.Errorf("StageWorkloadEnv was called despite missing key")
	}
}

func TestWake_SidecarAppSecrets_NoHostIdentity(t *testing.T) {
	id := newIdentity(t)
	ciphertext := sealEnv(t, id, secretbox.Envelope{"DATABASE_URL": "postgres://private"})
	vmm := &fakeVMM{}
	m := newTestManager(&fakeRunner{}, vmm)
	cb := req("sidecar-secret-no-key")
	cb.Sidecars = []WorkloadSpec{{
		Name: "proxy", Type: "sidecar", DriveID: "layer-sidecar-0",
		SealedSecrets: []SealedEnvEntry{{Key: "DATABASE_URL", Ciphertext: ciphertext}},
	}}
	if _, err := m.ColdBoot(context.Background(), cb); !errors.Is(err, ErrNoHostKey) {
		t.Fatalf("ColdBoot error = %v, want ErrNoHostKey", err)
	}
	if len(vmm.stagedWorkloadEnvs) != 0 {
		t.Fatal("StageWorkloadEnv was called without a host key")
	}
}

func TestWake_MultipleEntries_MergedIntoEnvelope(t *testing.T) {
	// The per-row storage shape means each secret is independently
	// sealed — schedd ships a slice, the Manager merges them. This test
	// pins the merge semantics: keys accumulate, last write wins.
	id := newIdentity(t)
	blobA := sealEnv(t, id, secretbox.Envelope{"A": "alpha"})
	blobB := sealEnv(t, id, secretbox.Envelope{"B": "beta"})
	// Re-seal A with a newer value to exercise last-write-wins.
	blobAnew := sealEnv(t, id, secretbox.Envelope{"A": "alpha2"})

	vmm := &fakeVMM{}
	m := newTestManager(&fakeRunner{}, vmm)
	m.SetHostIdentity(id)

	cb := req("merge")
	cb.SealedEnvEntries = []SealedEnvEntry{
		{Key: "A", Ciphertext: blobA},
		{Key: "B", Ciphertext: blobB},
		{Key: "A", Ciphertext: blobAnew}, // later row wins
	}

	if _, err := m.ColdBoot(context.Background(), cb); err != nil {
		t.Fatalf("ColdBoot: %v", err)
	}
	got := vmm.stagedSecrets[0].blob
	var env secretbox.Envelope
	if err := json.Unmarshal(got, &env); err != nil {
		t.Fatalf("decode: %v (blob=%s)", err, got)
	}
	if env["A"] != "alpha2" {
		t.Errorf("A=%q want alpha2 (last-write-wins)", env["A"])
	}
	if env["B"] != "beta" {
		t.Errorf("B=%q want beta", env["B"])
	}
}

func TestWake_NoHostIdentity_RefusesSealedEnv(t *testing.T) {
	// Critical security invariant: a wake that arrives with a sealed
	// blob but no host age configured MUST fail — never silently drop
	// the blob and pretend the wake succeeded. The wake is reported
	// up the stack and the guest does NOT come up.
	id := newIdentity(t)
	blob := sealEnv(t, id, secretbox.Envelope{"K": "v"})
	vmm := &fakeVMM{}
	m := newTestManager(&fakeRunner{}, vmm)
	// No SetHostIdentity — hostIdentity stays nil.

	cb := req("no-key")
	cb.SealedEnvEntries = entriesFromBlob(blob)

	_, err := m.ColdBoot(context.Background(), cb)
	if err == nil {
		t.Fatal("ColdBoot accepted sealed env without host key — that is a silent-data-loss bug")
	}
	if !errors.Is(err, ErrNoHostKey) {
		t.Errorf("err = %v, want ErrNoHostKey in chain", err)
	}
	if len(vmm.stagedSecrets) != 0 {
		t.Errorf("StageSecretsEnv was called despite missing key (%d calls)", len(vmm.stagedSecrets))
	}
}

func TestWake_TamperedCiphertext_FailsOpen(t *testing.T) {
	// A flipped byte in the ciphertext must reject the wake — the
	// Manager refuses to boot a VM whose env it cannot prove it staged.
	id := newIdentity(t)
	blob := sealEnv(t, id, secretbox.Envelope{"K": "v"})
	blob[len(blob)-1] ^= 0xFF
	vmm := &fakeVMM{}
	m := newTestManager(&fakeRunner{}, vmm)
	m.SetHostIdentity(id)

	cb := req("tamper")
	cb.SealedEnvEntries = entriesFromBlob(blob)

	_, err := m.ColdBoot(context.Background(), cb)
	if err == nil {
		t.Fatal("ColdBoot should fail on tampered ciphertext")
	}
	if !strings.Contains(err.Error(), "open sealed env") {
		t.Errorf("error does not mention open sealed env: %v", err)
	}
	if len(vmm.stagedSecrets) != 0 {
		t.Errorf("StageSecretsEnv called despite failed open")
	}
}

func TestUnsealRuntimeSecretsBindsCiphertextToAuthorizedKey(t *testing.T) {
	id := newIdentity(t)
	blob := sealEnv(t, id, secretbox.Envelope{"OTHER": "must-not-escape"})
	m := newTestManager(&fakeRunner{}, &fakeVMM{})
	m.SetHostIdentity(id)
	secrets, err := m.UnsealRuntimeSecrets(context.Background(), "app-1", []SealedEnvEntry{{Key: "DB_URL", Ciphertext: blob}}, "acct-1")
	if err == nil {
		t.Fatal("runtime unseal accepted ciphertext whose inner key differs from the allowlisted row")
	}
	if len(secrets) != 0 {
		t.Fatalf("runtime unseal returned unauthorized values: %#v", secrets)
	}
}

func TestWake_StageErr_FailsWakeAndCleansUp(t *testing.T) {
	// When StageSecretsEnv itself returns an error (e.g. missing drive1
	// chroot), the deferred cleanup runs and the instance does NOT
	// appear in m.live.
	id := newIdentity(t)
	blob := sealEnv(t, id, secretbox.Envelope{"K": "v"})
	vmm := &fakeVMM{stageSecretsErr: errors.New("drive1 missing")}
	m := newTestManager(&fakeRunner{}, vmm)
	m.SetHostIdentity(id)

	cb := req("stage-fail")
	cb.SealedEnvEntries = entriesFromBlob(blob)

	if _, err := m.ColdBoot(context.Background(), cb); err == nil {
		t.Fatal("ColdBoot should fail when StageSecretsEnv fails")
	}
	if _, ok := m.live["stage-fail"]; ok {
		t.Errorf("half-staged instance is registered — cleanup did not run")
	}
}

func TestWakeSecretAliasStagesOnlyDeclaredDestination(t *testing.T) {
	id := newIdentity(t)
	blob := sealEnv(t, id, secretbox.Envelope{"DATABASE_B": "selected-value"})
	vmm := &fakeVMM{}
	manager := newTestManager(&fakeRunner{}, vmm)
	manager.SetHostIdentity(id)
	boot := req("secret-alias")
	boot.SealedEnvEntries = []SealedEnvEntry{{Key: "DATABASE_URL", SourceKey: "DATABASE_B", Ciphertext: blob}, {Key: "SECOND_ALIAS", SourceKey: "DATABASE_B", Ciphertext: blob}}
	if _, err := manager.ColdBoot(t.Context(), boot); err != nil {
		t.Fatal(err)
	}
	if len(vmm.stagedSecrets) != 1 {
		t.Fatalf("staged files: %d", len(vmm.stagedSecrets))
	}
	var staged map[string]string
	if err := json.Unmarshal(vmm.stagedSecrets[0].blob, &staged); err != nil {
		t.Fatal(err)
	}
	if len(staged) != 2 || staged["DATABASE_URL"] != "selected-value" || staged["SECOND_ALIAS"] != "selected-value" {
		t.Fatal("decrypted staging did not retain alias destinations")
	}
	if _, extra := staged["DATABASE_B"]; extra {
		t.Fatal("source name escaped the explicit destination selection")
	}
}

func TestWakeSecretAliasRejectsWrongOrExtraSealedSources(t *testing.T) {
	for _, test := range []struct {
		name                string
		source, destination string
		inner               secretbox.Envelope
	}{
		{"wrong source", "DATABASE_B", "DATABASE_URL", secretbox.Envelope{"DATABASE_A": "hidden"}},
		{"extra source", "DATABASE_B", "DATABASE_URL", secretbox.Envelope{"DATABASE_B": "hidden", "EXTRA": "hidden"}},
		{"invalid destination", "DATABASE_B", "bad-key", secretbox.Envelope{"DATABASE_B": "hidden"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			id := newIdentity(t)
			vmm := &fakeVMM{}
			manager := newTestManager(&fakeRunner{}, vmm)
			manager.SetHostIdentity(id)
			boot := req("rejected-alias")
			boot.SealedEnvEntries = []SealedEnvEntry{{Key: test.destination, SourceKey: test.source, Ciphertext: sealEnv(t, id, test.inner)}}
			if _, err := manager.ColdBoot(t.Context(), boot); err == nil || strings.Contains(err.Error(), "hidden") {
				t.Fatalf("invalid alias accepted or disclosed: %v", err)
			}
			if len(vmm.stagedSecrets) != 0 {
				t.Fatal("rejected alias staged any decrypted value")
			}
		})
	}
}
