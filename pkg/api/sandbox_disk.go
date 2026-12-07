package api

// ValidSandboxNodeMinFreeDiskGB reports whether gb is a free-disk floor vmmd
// accepts (SandboxNodeMinFreeDiskGBMax in limits.go).
func ValidSandboxNodeMinFreeDiskGB(gb int) bool {
	return gb >= 0 && gb <= SandboxNodeMinFreeDiskGBMax
}
