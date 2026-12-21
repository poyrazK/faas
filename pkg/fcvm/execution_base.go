package fcvm

// adr: 171 — amendment 7: the runtime base this node boots for code runs.

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/onebox-faas/faas/pkg/imagechain"
	"github.com/onebox-faas/faas/pkg/wire"
)

// ErrExecutionBaseUnidentified: this node cannot name the base it would boot
// for a code run (no generation adopted yet, the base or its digest sidecar is
// missing, or the sidecar names no guest-init).
var ErrExecutionBaseUnidentified = errors.New("fcvm: execution base unidentified")

// executionBaseSidecarMax bounds the digest sidecar read; imaged writes four
// short lines.
const executionBaseSidecarMax = 4 << 10

// ExecutionBaseIdentity returns the sha256 hex of the runtime base this
// Manager attaches for baseKey, and of the guest-init that base embeds. It
// adopts the base generation this release configures first, exactly as a
// code-run boot does, so the answer is the base a template capture on this
// node will boot. schedd keys the node's templates by it: the fleet-wide
// current base producer names whichever node published last, and a node on
// another release boots a different base (ADR-171 amendment 7).
func (m *Manager) ExecutionBaseIdentity(ctx context.Context, baseKey string) (baseDigest, guestInitDigest string, err error) {
	if !m.backingEnabled() {
		return "", "", ErrExecutionNotConfigured
	}
	if !imagechain.ValidBaseKey(baseKey) {
		return "", "", fmt.Errorf("%w: invalid base key %q", ErrExecutionBaseUnidentified, baseKey)
	}
	if err := m.ensureBaseGeneration(ctx, baseKey, wire.ScanKeyForBaseKey(baseKey)); err != nil {
		return "", "", fmt.Errorf("%w: adopt %s: %w", ErrExecutionBaseUnidentified, baseKey, err)
	}
	path, err := m.fetchBackingFile(ctx, baseKey)
	if err != nil {
		return "", "", fmt.Errorf("%w: %w", ErrExecutionBaseUnidentified, err)
	}
	digest, err := m.fileDigest(path)
	if err != nil {
		return "", "", fmt.Errorf("%w: %w", ErrExecutionBaseUnidentified, err)
	}
	guest, err := m.executionBaseGuestInit(ctx, baseKey)
	if err != nil {
		return "", "", err
	}
	return strings.TrimPrefix(digest, "sha256:"), guest, nil
}

// executionBaseGuestInit reads the guest-init digest from the base's digest
// sidecar, which imaged writes beside the base and vmmd adopts with it.
func (m *Manager) executionBaseGuestInit(ctx context.Context, baseKey string) (string, error) {
	rc, err := m.storage.Get(ctx, baseKey+".digest")
	if err != nil {
		return "", fmt.Errorf("%w: read %s.digest: %w", ErrExecutionBaseUnidentified, baseKey, err)
	}
	defer func() { _ = rc.Close() }()
	guest, ok := parseBaseSidecarGuestInit(io.LimitReader(rc, executionBaseSidecarMax))
	if !ok {
		return "", fmt.Errorf("%w: %s.digest names no guest-init", ErrExecutionBaseUnidentified, baseKey)
	}
	return guest, nil
}

func parseBaseSidecarGuestInit(r io.Reader) (string, bool) {
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		if v, ok := strings.CutPrefix(strings.TrimSpace(scanner.Text()), "guest-init-sha256="); ok {
			v = strings.ToLower(v)
			return v, validBackingDigest(v)
		}
	}
	return "", false
}
