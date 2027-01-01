package agents

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// ErrAppVolumeNotShared refuses to give an app a volume of its creator's
// account when a teammate asks.
var ErrAppVolumeNotShared = errors.New("agents: the volume belongs to the app creator's account")

// AppVolume is a named volume an app attaches (ADR-20261228093500 §1).
type AppVolume struct {
	VolumeID  string
	Name      string
	MountPath string
	// VersionID is the version the app asked for; empty takes the newest at
	// each deploy.
	VersionID       string
	LatestVersionID string
	// DeployedVersionID is what its newest live production deployment reads.
	DeployedVersionID string
}

// AppVolumesSet replaces an app's volumes. AccountID owns the app and the
// volumes.
type AppVolumesSet struct {
	AccountID string
	AppID     string
	// Teammate marks a request by another member of the app's organization:
	// it may keep, move or remove the app's volumes but not add one.
	Teammate bool
	Volumes  []SandboxVolumeAttach
}

// AppVolumes lists an app's volumes in the order its VMs attach them.
func (s *Store) AppVolumes(ctx context.Context, appID string) ([]AppVolume, error) {
	rows, err := s.q.ListAppVolumes(ctx, s.pool, appID)
	if err != nil {
		return nil, fmt.Errorf("list app volumes: %w", err)
	}
	out := make([]AppVolume, len(rows))
	for i, r := range rows {
		out[i] = AppVolume{VolumeID: r.VolumeID, Name: r.Name, MountPath: r.MountPath, VersionID: r.VersionID,
			LatestVersionID: r.LatestVersionID, DeployedVersionID: r.DeployedVersionID}
	}
	return out, nil
}

// SetAppVolumes replaces the volumes an app attaches. Deployments made before
// keep what they read.
func (s *Store) SetAppVolumes(ctx context.Context, in AppVolumesSet) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := s.q.LockAppForVolumes(ctx, tx, sqlc.LockAppForVolumesParams{AppID: in.AppID, AccountID: in.AccountID}); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return fmt.Errorf("lock app: %w", err)
		}
		attached, err := s.q.ListAppVolumes(ctx, tx, in.AppID)
		if err != nil {
			return fmt.Errorf("list app volumes: %w", err)
		}
		had := make(map[string]bool, len(attached))
		for _, a := range attached {
			had[a.VolumeID] = true
		}
		if err := s.q.DeleteAppVolumes(ctx, tx, in.AppID); err != nil {
			return fmt.Errorf("clear app volumes: %w", err)
		}
		seen := make(map[string]bool, len(in.Volumes))
		for i, att := range in.Volumes {
			vol, err := s.lockAppVolume(ctx, tx, in.AccountID, att)
			if err != nil {
				return err
			}
			if seen[vol] {
				return ErrNamedVolumeTwice
			}
			seen[vol] = true
			if in.Teammate && !had[vol] {
				return ErrAppVolumeNotShared
			}
			if err := s.q.InsertAppVolume(ctx, tx, sqlc.InsertAppVolumeParams{AppID: in.AppID, VolumeID: vol, AccountID: in.AccountID,
				VersionID: att.Version, MountPath: att.MountPath, Position: int16(i), //nolint:gosec // G115: apid bounds the attachments.
			}); err != nil {
				return fmt.Errorf("attach app volume: %w", err)
			}
		}
		return nil
	})
}

// lockAppVolume locks a volume an app may read and checks the version asked
// for. A fork's private copy lives only as long as its session.
func (s *Store) lockAppVolume(ctx context.Context, tx pgx.Tx, accountID string, att SandboxVolumeAttach) (string, error) {
	vol, err := s.lockNamedVolume(ctx, tx, accountID, att.Volume)
	if err != nil {
		return "", err
	}
	if vol.Private {
		return "", ErrNamedVolumeNotFound
	}
	if att.Version == "" {
		return vol.ID, nil
	}
	if !isUUID(att.Version) {
		return "", ErrNamedVolumeVersionNotFound
	}
	ok, err := s.q.StoredSandboxNamedVolumeVersion(ctx, tx, sqlc.StoredSandboxNamedVolumeVersionParams{VersionID: att.Version, VolumeID: vol.ID})
	if err != nil {
		return "", fmt.Errorf("check sandbox volume version: %w", err)
	}
	if !ok {
		return "", ErrNamedVolumeVersionNotFound
	}
	return vol.ID, nil
}

// DeploymentVolume is a volume version a deployment reads
// (ADR-20261228093500 §2).
type DeploymentVolume struct {
	VolumeID  string
	VersionID string
	MountPath string
}

// DeploymentVolumes lists what a deployment reads, in the order its VMs
// attach them.
func (s *Store) DeploymentVolumes(ctx context.Context, deploymentID string) ([]DeploymentVolume, error) {
	rows, err := s.q.ListDeploymentVolumes(ctx, s.pool, deploymentID)
	if err != nil {
		return nil, fmt.Errorf("list deployment volumes: %w", err)
	}
	out := make([]DeploymentVolume, len(rows))
	for i, r := range rows {
		out[i] = DeploymentVolume{VolumeID: r.VolumeID, VersionID: r.VersionID, MountPath: r.MountPath}
	}
	return out, nil
}
