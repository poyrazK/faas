//go:build linux

package storage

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
}

// TestExclusiveStorageUnderOpenat2Fallback runs this package's openat2 tests again with
// the syscall forced off. faas-vmmd.service sets RestrictSUIDSGID=yes, whose
// seccomp filter answers every openat2 call with ENOSYS, so on a production
// node these code paths run openat2's userspace walk, not the syscall.
func TestExclusiveStorageUnderOpenat2Fallback(t *testing.T) {
	openat2.ForceFallbackForTest(t)
	for _, test := range openat2Tests {
		t.Run(test.name, test.run)
	}
}
