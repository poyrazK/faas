package api

// NodeVolumeDiskFullTitle is vmmd's Problem title for volumes its node has no
// disk for; schedd reads it (ADR-20270101200000 §4).
const NodeVolumeDiskFullTitle = "Node volume disk full"

// ValidSandboxNodeMinFreeDiskGB reports whether gb is a free-disk floor vmmd
// accepts (SandboxNodeMinFreeDiskGBMax in limits.go).
func ValidSandboxNodeMinFreeDiskGB(gb int) bool {
	return gb >= 0 && gb <= SandboxNodeMinFreeDiskGBMax
}

// LargestSandboxVolumeSessionGB is the volume disk of the largest session any
// plan allows: its workspace volume and as many named volumes as it attaches.
func LargestSandboxVolumeSessionGB() int {
	largest := 0
	for i := range SandboxVolumeMaxGB {
		largest = max(largest, SandboxVolumeMaxGB[i]+SandboxVolumeAttachMax[i]*SandboxNamedVolumeMaxGB[i])
	}
	return largest
}

// ValidSandboxVolumeNodeBudgetGB reports whether gb is a volume budget vmmd
// accepts: 0 (none), or one the largest session fits, which would otherwise
// wait for room that never comes.
func ValidSandboxVolumeNodeBudgetGB(gb int) bool {
	return gb == 0 || gb >= LargestSandboxVolumeSessionGB() && gb <= SandboxVolumeNodeBudgetGBMax
}
