//go:build linux

package storage

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/openat2"
)

// TestExclusiveStorageUnderOpenat2Fallback runs this package's openat2 tests again with
// the syscall forced off. faas-vmmd.service sets RestrictSUIDSGID=yes, whose
// seccomp filter answers every openat2 call with ENOSYS, so on a production
// node these code paths run openat2's userspace walk, not the syscall.
func TestExclusiveStorageUnderOpenat2Fallback(t *testing.T) {
	openat2.ForceFallbackForTest(t)
	for _, test := range []struct {
		name string
		run  func(*testing.T)
	}{
		{"TestCheckPrivateExclusiveRootRefusesSharedOrOpenTrees", TestCheckPrivateExclusiveRootRefusesSharedOrOpenTrees},
		{"TestDeleteExclusiveRemovesOnlyTheObjectAndItsOwnDirectories", TestDeleteExclusiveRemovesOnlyTheObjectAndItsOwnDirectories},
		{"TestDeleteExclusiveNeverFollowsALinkedDirectory", TestDeleteExclusiveNeverFollowsALinkedDirectory},
		{"TestLocalExclusivePublicationNamesOnlyCompleteSparseArtifact", TestLocalExclusivePublicationNamesOnlyCompleteSparseArtifact},
		{"TestLocalExclusivePublicationFailuresLeaveNoTemporaryNames", TestLocalExclusivePublicationFailuresLeaveNoTemporaryNames},
		{"TestLocalExclusivePublicationRefusesChangedDirectoryAndSymlinks", TestLocalExclusivePublicationRefusesChangedDirectoryAndSymlinks},
		{"TestLocalExclusivePublicationConcurrentCommitCannotReplace", TestLocalExclusivePublicationConcurrentCommitCannotReplace},
		{"TestLocalExclusivePublicationProducerDeathLeavesNoScratchName", TestLocalExclusivePublicationProducerDeathLeavesNoScratchName},
		{"TestLocalExclusiveReceiptObservesOriginalAllocatedBytes", TestLocalExclusiveReceiptObservesOriginalAllocatedBytes},
		{"TestLocalExclusiveReceiptRefusesReplacementMutationAndAliases", TestLocalExclusiveReceiptRefusesReplacementMutationAndAliases},
		{"TestLocalExclusiveReceiptFailsWithoutAdoptingNamedObject", TestLocalExclusiveReceiptFailsWithoutAdoptingNamedObject},
		{"TestLocalCaptureCohortRetirementAndReplay", TestLocalCaptureCohortRetirementAndReplay},
		{"TestLocalCaptureCohortRetirementRejectsReplacement", TestLocalCaptureCohortRetirementRejectsReplacement},
		{"TestLocalCaptureCohortRetirementRejectsMixedOrUnexpectedObjects", TestLocalCaptureCohortRetirementRejectsMixedOrUnexpectedObjects},
		{"TestLocalCaptureCohortRetirementResumesAfterMoveAndPartialDelete", TestLocalCaptureCohortRetirementResumesAfterMoveAndPartialDelete},
		{"TestLocalCaptureCohortRetirementRoutesOneOriginalBackend", TestLocalCaptureCohortRetirementRoutesOneOriginalBackend},
	} {
		t.Run(test.name, test.run)
	}
}
