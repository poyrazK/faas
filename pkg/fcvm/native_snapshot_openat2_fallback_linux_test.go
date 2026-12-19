//go:build linux

package fcvm

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/openat2"
)

// openat2Tests are this package's tests of the code that opens paths through
// pkg/openat2. They run again with the syscall forced off, and inside
// faas-vmmd.service's sandbox on metal hosts.
var openat2Tests = []struct {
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
}

// TestNativeSnapshotPublicationUnderOpenat2Fallback runs this package's openat2 tests again with
// the syscall forced off. faas-vmmd.service sets RestrictSUIDSGID=yes, whose
// seccomp filter answers every openat2 call with ENOSYS, so on a production
// node these code paths run openat2's userspace walk, not the syscall.
func TestNativeSnapshotPublicationUnderOpenat2Fallback(t *testing.T) {
	openat2.ForceFallbackForTest(t)
	for _, test := range openat2Tests {
		t.Run(test.name, test.run)
	}
}
