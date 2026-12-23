// adr:20261019121546 — control-plane credential receipts for enforced candidates' buckets.
package apidserver

import (
	"context"
	"crypto/subtle"
	"errors"
	"log/slog"
	"time"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/object"
	"github.com/onebox-faas/faas/pkg/bindingprobe"
	"github.com/onebox-faas/faas/pkg/objectreadprobe"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/state"
)

var (
	errCandidateObjectStorageUnavailable = errors.New("candidate object storage credential cannot be opened")
	errCandidateObjectStorageChanged     = errors.New("candidate object storage delivery does not match its binding")
	errCandidateObjectStorageProbe       = errors.New("candidate object storage canary did not pass")
)

type objectStorageCanary func(ctx context.Context, prefix, mode string, getenv func(string) string) api.ObjectStorageBindingProbeReport
type restoredObjectCanary func(ctx context.Context, spec objectreadprobe.Spec, getenv func(string) string) api.ObjectStorageReadProbeReport

// verifyCandidateCredentials records receipts for the graph's unverified
// managed PostgreSQL and object storage deliveries before activation.
func (b *environmentGitOpsBackend) verifyCandidateCredentials(ctx context.Context, graphID string) error {
	if err := b.verifyCandidatePostgresCredentials(ctx, graphID); err != nil {
		return err
	}
	return b.verifyCandidateObjectStorageCredentials(ctx, graphID)
}

func (b *environmentGitOpsBackend) verifyCandidateObjectStorageCredentials(ctx context.Context, graphID string) error {
	store, ok := b.intent.(state.EnvironmentQualificationObjectStorageStore)
	if !ok || graphID == "" {
		return nil
	}
	checks, err := store.PendingEnvironmentQualificationObjectStorageChecks(ctx, graphID)
	if err != nil {
		return err
	}
	verify := b.server.candidateObjectStorageVerifier
	if verify == nil {
		verify = verifyCandidateObjectStorageCredential
	}
	for _, check := range checks {
		if err := verify(ctx, check); err != nil {
			// Verifier errors are sentinels; they never carry keys or bucket contents.
			slog.WarnContext(ctx, "candidate object storage credential was not verified",
				"request_id", check.RequestID, "credential_id", check.CredentialID, "error", err)
			continue
		}
		if err := store.RecordEnvironmentQualificationObjectStorageReceipt(ctx, check); err != nil && !errors.Is(err, state.ErrBindingPromotionChanged) {
			return err
		}
	}
	return nil
}

func verifyCandidateObjectStorageCredential(ctx context.Context, c state.EnvironmentQualificationObjectStorageCheck) error {
	return verifyCandidateObjectStorageCredentialWith(ctx, hostCredentialIdentities(), hostCredentialHMACKey(), candidateObjectStorageCanary, bindingprobe.ObjectStorageRead, c)
}

func candidateObjectStorageCanary(ctx context.Context, prefix, mode string, getenv func(string) string) api.ObjectStorageBindingProbeReport {
	if mode == "read" {
		return bindingprobe.ObjectStorage(ctx, prefix, getenv)
	}
	return bindingprobe.ObjectStorageWrite(ctx, prefix, mode, getenv)
}

// verifyCandidateObjectStorageCredentialWith opens each of the six sealed
// deliveries with the host identities, requires its fingerprint, and runs the
// bucket canary in the check's mode with exactly those values. A keyless
// binding (ADR-20261208152756) has no key to run the canary with: its
// deliveries are opened and fingerprinted the same way, and its credentials
// URL must name the guest endpoint for its bucket; the runtime probe checks
// the credentials themselves.
func verifyCandidateObjectStorageCredentialWith(ctx context.Context, identities []*agekey.Identity, hmacKey []byte,
	canary objectStorageCanary, read restoredObjectCanary, c state.EnvironmentQualificationObjectStorageCheck) error {
	if len(identities) == 0 || len(hmacKey) == 0 {
		return errCandidateObjectStorageUnavailable
	}
	if candidateObjectStorageKeyless(c) {
		return verifyKeylessCandidateObjectStorage(identities, hmacKey, c)
	}
	keys := object.ObjectStorageBindingSecretKeys(c.Prefix)
	expected := map[string]bool{keys.Endpoint: true, keys.Region: true, keys.Bucket: true,
		keys.AccessKeyID: true, keys.SecretAccessKey: true, keys.AddressingStyle: true}
	values, err := openCandidateObjectStorageDeliveries(identities, hmacKey, c.Secrets, expected)
	if err != nil {
		return err
	}
	if len(values) != len(expected) {
		return errCandidateObjectStorageChanged
	}
	getenv := func(key string) string { return values[key] }
	if c.RestoredObjectRequirement != "" {
		return verifyCandidateRestoredObject(ctx, read, c, getenv)
	}
	report := canary(ctx, c.Prefix, c.Mode, getenv)
	wantMode := c.Mode
	if wantMode == "read" {
		wantMode = ""
	}
	if !report.Passed() || report.Mode != wantMode {
		return errCandidateObjectStorageProbe
	}
	return nil
}

// candidateObjectStorageKeyless reports a check on a keyless binding: its
// deliveries carry the credentials URL.
func candidateObjectStorageKeyless(c state.EnvironmentQualificationObjectStorageCheck) bool {
	for _, secret := range c.Secrets {
		if secret.Key == c.Prefix+api.ObjectStorageKeylessCredentialsURISuffix {
			return true
		}
	}
	return false
}

func verifyKeylessCandidateObjectStorage(identities []*agekey.Identity, hmacKey []byte, c state.EnvironmentQualificationObjectStorageCheck) error {
	allowed := map[string]bool{}
	for _, suffix := range api.ObjectStorageKeylessBindingSuffixes {
		allowed[c.Prefix+suffix] = true
	}
	for _, key := range api.ObjectStorageKeylessAWSDefaults {
		allowed[key] = true
	}
	values, err := openCandidateObjectStorageDeliveries(identities, hmacKey, c.Secrets, allowed)
	if err != nil {
		return err
	}
	for _, suffix := range api.ObjectStorageKeylessBindingSuffixes {
		if values[c.Prefix+suffix] == "" {
			return errCandidateObjectStorageChanged
		}
	}
	if values[c.Prefix+api.ObjectStorageKeylessCredentialsURISuffix] != api.WorkloadObjectCredentialsURL(values[c.Prefix+"_BUCKET"]) {
		return errCandidateObjectStorageChanged
	}
	return nil
}

// openCandidateObjectStorageDeliveries opens each delivery with the host
// identities and requires its fingerprint; a delivery outside allowed means
// the binding changed.
func openCandidateObjectStorageDeliveries(identities []*agekey.Identity, hmacKey []byte, secrets []state.EnvironmentQualificationObjectStorageSecret, allowed map[string]bool) (map[string]string, error) {
	values := make(map[string]string, len(allowed))
	for _, s := range secrets {
		if !allowed[s.Key] {
			return nil, errCandidateObjectStorageChanged
		}
		var matching []*agekey.Identity
		for _, id := range identities {
			if id != nil && id.Recipient().String() == s.Kid {
				matching = append(matching, id)
			}
		}
		envelope, err := secretbox.OpenMulti(matching, s.Ciphertext)
		if len(matching) == 0 || err != nil || len(envelope) != 1 {
			return nil, errCandidateObjectStorageUnavailable
		}
		value := envelope[s.Key]
		fingerprint, err := secretbox.ValueFingerprint([]byte(value), hmacKey)
		if value == "" || err != nil || subtle.ConstantTimeCompare([]byte(fingerprint), []byte(s.ValueHash)) != 1 {
			return nil, errCandidateObjectStorageChanged
		}
		values[s.Key] = value
	}
	return values, nil
}

func verifyCandidateRestoredObject(ctx context.Context, read restoredObjectCanary, c state.EnvironmentQualificationObjectStorageCheck, getenv func(string) string) error {
	if c.RestoredObjectProbe == nil || c.Mode != "read" ||
		(c.Permission != api.ObjectBucketPermissionRead && c.Permission != api.ObjectBucketPermissionReadWrite) {
		return errCandidateObjectStorageChanged
	}
	spec, ok := c.RestoredObjectProbe.Match(c.Prefix, c.RestoredObjectRequirement, time.Now())
	if !ok || !spec.MatchesDestination(getenv(c.Prefix+"_ENDPOINT"), getenv(c.Prefix+"_REGION"), getenv(c.Prefix+"_BUCKET")) {
		return errCandidateObjectStorageChanged
	}
	_, expires, _ := api.ParseRestoredObjectPolicy(c.RestoredObjectRequirement)
	bounded, cancel := context.WithDeadline(ctx, expires)
	defer cancel()
	report := read(bounded, spec, getenv)
	if bounded.Err() != nil || !time.Now().Before(expires) || !report.Passed || report.Code != "verified" ||
		report.Prefix != spec.Prefix || report.SHA256 != spec.SHA256 || report.Bytes < 0 || report.Bytes > objectreadprobe.MaxBytes {
		return errCandidateObjectStorageProbe
	}
	return nil
}
