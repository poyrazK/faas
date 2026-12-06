// Package oci — error sentinels for the puller-side failure modes.
//
// ADR-021 (image digest enforcement hardening, G1): pkg/api.SentinelToCode
// lifts these three sentinels to the RFC 7807 codes
// CodeImageNotFound (422), CodeImageEgressDenied (403), and
// CodeImageManifestInvalid (422). imaged writes the resulting code
// into deployments.error_code at the markDeployFailed helper, so a
// customer / dashboard can branch on a stable string rather than
// parsing the free-text deployments.error.
//
// Sentinels are wrapped at the failure site via fmt.Errorf("%w: …",
// sentinel, …) so errors.Is matches both the bare sentinel and any
// %w-wrapped form. IsImageTerminal is the cheap pre-check.
//
// ErrEgressDenied (the original egress denylist sentinel) is preserved
// for backwards compat with pkg/oci consumers that already check it
// via errors.Is; ADRs above added ErrImageEgressDenied as the new
// single-source-of-truth sentinel that pkg/api.SentinelToCode consults.
// IsImageTerminal treats both as terminal.
package oci

import (
	"errors"

	"github.com/onebox-faas/faas/pkg/api"
)

// ErrImageNotFound is wrapped into the error returned from
// RegistryClient.PullDigest when the registry HTTP returns 404 on
// the manifest blob. Distinct from a parse failure (which yields
// ErrImageManifestInvalid) and from the upstream-hop dial-failure
// (which yields ErrImageEgressDenied via the egress denylist).
var ErrImageNotFound = errors.New("oci: image not found")

// ErrImageEgressDenied is wrapped into the error returned from
// EgressDialContext when the resolved IP is in the egress denylist
// (RFC1918, link-local, IMDS 169.254/16, ULA, multicast — see
// pkg/oci/egress.go). Security-class signal: surfaced as the 403
// code ImageEgressDenied, distinct from the 422 validation codes
// so customers can tell the policy block apart from a 404.
var ErrImageEgressDenied = errors.New("oci: egress denied by policy")

// ErrImageManifestInvalid is wrapped into the error returned from
// manifest readers when content fails digest/schema validation or
// cannot be resolved to a compatible single-
// platform Manifest, or when full-rootfs startup prerequisites fail. The
// two-drive build path requires a flat
// per-platform manifest to compute the above-base layer list
// (see pkg/imaged/handler.go::aboveBaseLayers).
var ErrImageManifestInvalid = errors.New("oci: manifest invalid")

// ErrLayersNotAboveBase is wrapped into the error returned from
// pkg/oci/image.go::LayersAboveBase when the app's diff_ids are
// not a strict prefix of the base image's diff_ids (ADR-141
// §Decision 3). The dispatch in pkg/imaged/handler.go::buildImageLayer
// uses errors.Is(err, oci.ErrLayersNotAboveBase) — never a string
// match — so future wrapping (telemetry, retries) cannot bypass the
// fallback path. Auto-fallback to the full-rootfs build on paid
// plans lands in commit 6; today-equivalent failure surfaces the
// canonical sentinel so pkg/api.SentinelToCode maps it to
// CodeImageManifestInvalid (422, same shape as a malformed manifest).
var ErrLayersNotAboveBase = errors.New("oci: app diff_ids not a prefix of base diff_ids (full-rootfs required)")

// ErrStatelessOnlyViolation is wrapped into the error returned from
// imaged's buildImageLayer when the resolved OCI image name matches
// StatefulBaseImageDenylist (pkg/imaged/base.go). Wave 0 / year-one
// stateless-only contract — the platform does not run a stateful
// service (postgres / redis / mysql / mongo) as the customer's base
// image; they must use a managed service (Neon / Upstash / PlanetScale
// / MongoDB Atlas) and inject credentials via `faas secrets set`.
// Lifted to RFC 7807 CodeStatelessOnlyViolation (422) by SentinelToCode.
var ErrStatelessOnlyViolation = errors.New("oci: stateless-only violation")

// (Legacy ErrEgressDenied is declared in pkg/oci/egress.go to keep its
// original home; IsImageTerminal below consults it directly.)

// IsImageTerminal reports whether err is one of the three puller-side
// sentinels above. Use it as a cheap pre-check before falling
// through to errors.As / LiftSentinel.
//
// IsImageTerminal also accepts the legacy ErrEgressDenied sentinel
// so older pkg/oci call sites that wrap only that one still report
// as terminal — ADR-021 closes the gap by adding ErrImageEgressDenied
// as the canonical sentinel, but existing wrapping sites continue
// to behave correctly. ADR-141 widens the set to include the new
// ErrLayersNotAboveBase so terminal-image shortcuts (e.g. billing
// skip) don't fire on a prefix-check failure that is the dispatch
// trigger for full-rootfs (commit 6).
func IsImageTerminal(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, ErrImageNotFound) ||
		errors.Is(err, ErrImageEgressDenied) ||
		errors.Is(err, ErrImageManifestInvalid) ||
		errors.Is(err, ErrStatelessOnlyViolation) ||
		errors.Is(err, ErrLayersNotAboveBase) ||
		errors.Is(err, ErrEgressDenied)
}

// EgressDeniedMessage is the literal substring sentinels carry
// ("oci: egress denied by policy" → "egress denied"). Surfaced so
// callers comparing against a persisted LastError *string* (not an
// error value, where errors.Is is the right tool) can pin the
// marker without taking a hard dependency on the full sentinel text.
// cmd/e2e asserts against this constant; a future tweak to the
// sentinel's Error() must keep this substring for backwards
// compatibility.
const EgressDeniedMessage = "egress denied"

// SentinelToCode maps a pkg/oci puller-side sentinel error to its
// stable RFC 7807 code from pkg/api (ADR-021). Returns ("", false)
// when err doesn't wrap any of the three sentinels — callers fall
// through to their generic failure path.
//
// This is the single source of truth for the sentinel → code
// mapping; imaged's buildImageLayer handler and any future pkg/oci
// consumer consult this rather than matching strings. The mapping
// lives in pkg/oci (the package that owns the sentinels) and reads
// from pkg/api (the package that owns the codes) — the dependency
// direction pkg/oci → pkg/api is already established and load-bearing.
func SentinelToCode(err error) (code string, ok bool) {
	if err == nil {
		return "", false
	}
	switch {
	case errors.Is(err, ErrImageNotFound):
		return api.CodeImageNotFound, true
	case errors.Is(err, ErrImageEgressDenied):
		return api.CodeImageEgressDenied, true
	case errors.Is(err, ErrImageManifestInvalid):
		return api.CodeImageManifestInvalid, true
	case errors.Is(err, ErrStatelessOnlyViolation):
		return api.CodeStatelessOnlyViolation, true
	case errors.Is(err, ErrLayersNotAboveBase):
		// ADR-141 §Decision 3: full-rootfs is the auto-recovery
		// path; ErrLayersNotAboveBase surfaces the canonical 422
		// (CodeImageManifestInvalid) when the customer opts out
		// of full-rootfs (FullRootfsOverride=&false) or runs on
		// the Free plan without an explicit override.
		return api.CodeImageManifestInvalid, true
	}
	return "", false
}

// RegistryStatusError is a registry's non-success HTTP answer to a manifest
// or token request. Its message is the one those paths always returned; the
// status lets a caller tell a refused credential (401, 403) from an outage
// without parsing text (ADR-20261205140000).
type RegistryStatusError struct {
	Status int
	Msg    string
}

func (e *RegistryStatusError) Error() string { return e.Msg }

// RegistryStatus is the HTTP status of the registry answer err carries, or 0.
func RegistryStatus(err error) int {
	var status *RegistryStatusError
	if errors.As(err, &status) {
		return status.Status
	}
	return 0
}
