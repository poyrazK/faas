package api

import (
	"strings"
	"testing"
)

// The plan token binds an atomic release's tag pins: another digest or tag is
// another release, while the casing of a workload name is not.
func TestProjectSafeReleasePolicyIDBindsImagePins(t *testing.T) {
	pin := ProjectImagePin{Image: "ghcr.io/acme/web:1.4", Digest: "ghcr.io/acme/web@sha256:" + strings.Repeat("a", 64)}
	base := &ProjectSafeRelease{PreviousReleaseID: "release-1"}
	pinned := &ProjectSafeRelease{PreviousReleaseID: "release-1", ImagePins: map[string]ProjectImagePin{"web": pin}}
	if ProjectSafeReleasePolicyID(base) == ProjectSafeReleasePolicyID(pinned) {
		t.Fatal("pins did not change the release policy identity")
	}
	moved := pin
	moved.Digest = "ghcr.io/acme/web@sha256:" + strings.Repeat("b", 64)
	if ProjectSafeReleasePolicyID(pinned) == ProjectSafeReleasePolicyID(&ProjectSafeRelease{PreviousReleaseID: "release-1", ImagePins: map[string]ProjectImagePin{"web": moved}}) {
		t.Fatal("a different digest kept the same release policy identity")
	}
	retagged := pin
	retagged.Image = "ghcr.io/acme/web:1.5"
	if ProjectSafeReleasePolicyID(pinned) == ProjectSafeReleasePolicyID(&ProjectSafeRelease{PreviousReleaseID: "release-1", ImagePins: map[string]ProjectImagePin{"web": retagged}}) {
		t.Fatal("a different tag kept the same release policy identity")
	}
	upper := &ProjectSafeRelease{PreviousReleaseID: "release-1", ImagePins: map[string]ProjectImagePin{"Web": pin}}
	if ProjectSafeReleasePolicyID(pinned) != ProjectSafeReleasePolicyID(upper) {
		t.Fatal("workload name casing changed the release policy identity")
	}
}
