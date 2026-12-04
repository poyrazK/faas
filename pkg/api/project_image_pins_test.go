package api

import (
	"strings"
	"testing"
)

// The plan token binds an atomic release's tag pins: another digest is another
// release, while the casing of a workload name is not.
func TestProjectSafeReleasePolicyIDBindsImagePins(t *testing.T) {
	pin := "ghcr.io/acme/web@sha256:" + strings.Repeat("a", 64)
	base := &ProjectSafeRelease{PreviousReleaseID: "release-1"}
	pinned := &ProjectSafeRelease{PreviousReleaseID: "release-1", ImagePins: map[string]string{"web": pin}}
	if ProjectSafeReleasePolicyID(base) == ProjectSafeReleasePolicyID(pinned) {
		t.Fatal("pins did not change the release policy identity")
	}
	moved := &ProjectSafeRelease{PreviousReleaseID: "release-1", ImagePins: map[string]string{"web": "ghcr.io/acme/web@sha256:" + strings.Repeat("b", 64)}}
	if ProjectSafeReleasePolicyID(pinned) == ProjectSafeReleasePolicyID(moved) {
		t.Fatal("a different digest kept the same release policy identity")
	}
	upper := &ProjectSafeRelease{PreviousReleaseID: "release-1", ImagePins: map[string]string{"Web": pin}}
	if ProjectSafeReleasePolicyID(pinned) != ProjectSafeReleasePolicyID(upper) {
		t.Fatal("workload name casing changed the release policy identity")
	}
}
