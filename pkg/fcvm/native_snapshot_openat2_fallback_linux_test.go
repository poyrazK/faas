//go:build linux

package fcvm

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/openat2"
)

// TestNativeSnapshotPublicationUnderOpenat2Fallback runs this package's openat2 tests again with
// the syscall forced off. faas-vmmd.service sets RestrictSUIDSGID=yes, whose
// seccomp filter answers every openat2 call with ENOSYS, so on a production
// node these code paths run openat2's userspace walk, not the syscall.
func TestNativeSnapshotPublicationUnderOpenat2Fallback(t *testing.T) {
	openat2.ForceFallbackForTest(t)
	for _, test := range []struct {
		name string
		run  func(*testing.T)
	}{
		{"TestNativePublicationIntentSurvivesJournalLossWithoutAdoption", TestNativePublicationIntentSurvivesJournalLossWithoutAdoption},
		{"TestNativePublicationIntentRefusesCorruptionAliasesAndReplacement", TestNativePublicationIntentRefusesCorruptionAliasesAndReplacement},
		{"TestNativePublicationDirectoryLifetimeOwnership", TestNativePublicationDirectoryLifetimeOwnership},
		{"TestNativePublicationStartupFailureReleasesUnassignedDaemonLocks", TestNativePublicationStartupFailureReleasesUnassignedDaemonLocks},
		{"TestNativePublicationRootRejectsUnsafePlacementBeforeIntent", TestNativePublicationRootRejectsUnsafePlacementBeforeIntent},
		{"TestNativePublicationDiskIntentFencesOutputBeforeAndAfterIO", TestNativePublicationDiskIntentFencesOutputBeforeAndAfterIO},
		{"TestNativePublicationBeginCrashRetainsOnlyIntent", TestNativePublicationBeginCrashRetainsOnlyIntent},
		{"TestNativePublicationObjectReceiptsSurviveRestartWithoutAdoption", TestNativePublicationObjectReceiptsSurviveRestartWithoutAdoption},
		{"TestNativePublicationObjectReceiptRefusesCorruptionAndSubstitution", TestNativePublicationObjectReceiptRefusesCorruptionAndSubstitution},
		{"TestNativePublicationObjectReceiptMustMatchOriginalIntentKey", TestNativePublicationObjectReceiptMustMatchOriginalIntentKey},
		{"TestNativeSnapshotArtifactRetirementIsConditionalAndClosesRestore", TestNativeSnapshotArtifactRetirementIsConditionalAndClosesRestore},
		{"TestNativeSnapshotArtifactRetirementRequiresCompleteOriginalReceipts", TestNativeSnapshotArtifactRetirementRequiresCompleteOriginalReceipts},
		{"TestNativeSnapshotArtifactRetirementPreflightsBackendBeforeMarker", TestNativeSnapshotArtifactRetirementPreflightsBackendBeforeMarker},
		{"TestNativeSnapshotArtifactRetirementRecoversAfterJournalRestart", TestNativeSnapshotArtifactRetirementRecoversAfterJournalRestart},
		{"TestNativeSnapshotArtifactRetirementPageAdvancesPastFailureAndWraps", TestNativeSnapshotArtifactRetirementPageAdvancesPastFailureAndWraps},
	} {
		t.Run(test.name, test.run)
	}
}
