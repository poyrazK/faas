//go:build linux

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"time"
)

// muslLoadTimeout bounds one check of a preset's libraries.
const muslLoadTimeout = 10 * time.Second

// mountAgentPresetBase mounts the shared base beside the agent's own image,
// read-only, and links the presets into the image. The boot detached the
// base when it made the image the root; its device is still attached.
func mountAgentPresetBase(preset string) error {
	if err := os.MkdirAll(agentPresetBaseDir, 0o755); err != nil {
		return fmt.Errorf("create %s: %w", agentPresetBaseDir, err)
	}
	flags := uintptr(syscall.MS_RDONLY | syscall.MS_NOSUID | syscall.MS_NODEV)
	if err := syscall.Mount(baseDevice(), agentPresetBaseDir, "ext4", flags, "noload"); err != nil {
		return fmt.Errorf("mount the base %s: %w", baseDevice(), err)
	}
	return linkAgentPreset("/", preset, runMuslLoader)
}

// runMuslLoader runs the image's musl loader. With --list it loads a program
// and its libraries without starting it, and fails on a missing one or symbol.
func runMuslLoader(args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), muslLoadTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, muslLoader, args...) //nolint:gosec // programs of the base.
	cmd.Env = []string{}
	out, err := cmd.CombinedOutput()
	if exit := (*exec.ExitError)(nil); ctx.Err() == nil && errors.As(err, &exit) {
		return fmt.Errorf("%w: %w: %s", errMuslLoad, err, bytes.TrimSpace(out[:min(len(out), 512)]))
	}
	return err
}
