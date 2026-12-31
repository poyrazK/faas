//go:build linux

package main

import (
	"fmt"
	"os"
	"syscall"
)

// mountAgentPresetBase mounts the shared base beside the agent's own image,
// read-only, and links the presets into the image. The boot detached the
// base when it made the image the root; its device is still attached.
func mountAgentPresetBase() error {
	if err := os.MkdirAll(agentPresetBaseDir, 0o755); err != nil {
		return fmt.Errorf("create %s: %w", agentPresetBaseDir, err)
	}
	flags := uintptr(syscall.MS_RDONLY | syscall.MS_NOSUID | syscall.MS_NODEV)
	if err := syscall.Mount(baseDevice(), agentPresetBaseDir, "ext4", flags, "noload"); err != nil {
		return fmt.Errorf("mount the base %s: %w", baseDevice(), err)
	}
	return linkAgentPreset("/")
}
