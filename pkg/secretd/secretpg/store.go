// Package secretpg is secretd's Postgres store (ADR-20261110210000 §3).
package secretpg

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/secretd"
	"github.com/onebox-faas/faas/pkg/secretd/secretpg/sqlc"
	"github.com/onebox-faas/faas/pkg/state"
)

// Store reads apps and nodes through the state store and writes secretd's
// grants and audit. db is a pool or connection logged in as faas_secretd.
type Store struct {
	db    sqlc.DBTX
	q     *sqlc.Queries
	state *state.PgStore
}

// New returns a store over db; st reads apps, accounts and nodes.
func New(db sqlc.DBTX, st *state.PgStore) *Store {
	return &Store{db: db, q: sqlc.New(), state: st}
}

var _ secretd.Store = (*Store)(nil)

// NodeIDByName implements secretd.Store: only an active node answers.
func (s *Store) NodeIDByName(ctx context.Context, name string) (string, error) {
	node, err := s.state.ComputeNodeByName(ctx, name)
	if errors.Is(err, state.ErrNotFound) {
		return "", secretd.ErrUnknownNode
	}
	if err != nil {
		return "", fmt.Errorf("secretpg: node by name: %w", err)
	}
	if !node.Active {
		return "", secretd.ErrUnknownNode
	}
	return node.ID, nil
}

// AppTarget implements secretd.Store.
func (s *Store) AppTarget(ctx context.Context, appID string) (secretd.AppTarget, error) {
	app, err := s.state.AppByID(ctx, appID)
	if err != nil {
		return secretd.AppTarget{}, fmt.Errorf("secretpg: app: %w", err)
	}
	account, err := state.AppResourceAccount(ctx, s.state, app)
	if err != nil {
		return secretd.AppTarget{}, fmt.Errorf("secretpg: app resource account: %w", err)
	}
	return secretd.AppTarget{OwnerNodeID: app.NodeID, AccountID: account.ID}, nil
}

func pgUUID(id string) (pgtype.UUID, error) {
	u, err := uuid.Parse(id)
	if err != nil {
		return pgtype.UUID{}, fmt.Errorf("secretpg: bad id %q: %w", id, err)
	}
	return pgtype.UUID{Bytes: u, Valid: true}, nil
}

func pgTime(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t, Valid: true} }

// GrantValid implements secretd.Store.
func (s *Store) GrantValid(ctx context.Context, appID, nodeID string, at time.Time) (bool, error) {
	app, err := pgUUID(appID)
	if err != nil {
		return false, err
	}
	node, err := pgUUID(nodeID)
	if err != nil {
		return false, err
	}
	return s.q.SecretGrantValid(ctx, s.db, sqlc.SecretGrantValidParams{AppID: app, NodeID: node, At: pgTime(at)})
}

// UpsertGrant implements secretd.Store.
func (s *Store) UpsertGrant(ctx context.Context, appID, nodeID, grantedByNodeID string, expiresAt time.Time) (time.Time, error) {
	app, err := pgUUID(appID)
	if err != nil {
		return time.Time{}, err
	}
	node, err := pgUUID(nodeID)
	if err != nil {
		return time.Time{}, err
	}
	by, err := pgUUID(grantedByNodeID)
	if err != nil {
		return time.Time{}, err
	}
	got, err := s.q.UpsertSecretGrant(ctx, s.db, sqlc.UpsertSecretGrantParams{
		AppID: app, NodeID: node, GrantedByNodeID: by, ExpiresAt: pgTime(expiresAt),
	})
	if err != nil {
		return time.Time{}, fmt.Errorf("secretpg: upsert grant: %w", err)
	}
	return got.Time, nil
}

// RecordOpen implements secretd.Store.
func (s *Store) RecordOpen(ctx context.Context, nodeID, appID, via string, entries int) error {
	app, err := pgUUID(appID)
	if err != nil {
		return err
	}
	node, err := pgUUID(nodeID)
	if err != nil {
		return err
	}
	if err := s.q.InsertSecretOpenAudit(ctx, s.db, sqlc.InsertSecretOpenAuditParams{
		NodeID: node, AppID: app, Via: via, Entries: int32(min(entries, 1<<30)),
	}); err != nil {
		return fmt.Errorf("secretpg: record open: %w", err)
	}
	return nil
}

// CaptureKey implements secretd.Store: a live sealed crash capture's app and
// key, or a sealed park or warm snapshot's (ADR-20261110210000 slice 3d-3).
// Both are keyed by a random capture id, so the two never collide.
func (s *Store) CaptureKey(ctx context.Context, captureID string) (string, []byte, error) {
	id, err := pgUUID(captureID)
	if err != nil {
		return "", nil, secretd.ErrUnknownCapture
	}
	row, err := s.q.CrashCaptureSealedKey(ctx, s.db, id)
	if err == nil {
		return uuid.UUID(row.AppID.Bytes).String(), row.SealedKey, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return "", nil, fmt.Errorf("secretpg: capture key: %w", err)
	}
	snap, err := s.q.SnapshotSealedKey(ctx, s.db, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil, secretd.ErrUnknownCapture
	}
	if err != nil {
		return "", nil, fmt.Errorf("secretpg: snapshot capture key: %w", err)
	}
	return uuid.UUID(snap.AppID.Bytes).String(), snap.SealedKey, nil
}

// SidecarEnv implements secretd.Store: the deployment must be appID's.
func (s *Store) SidecarEnv(ctx context.Context, appID, deploymentID, sidecarName string) (map[string][]byte, error) {
	if _, err := uuid.Parse(deploymentID); err != nil {
		return nil, secretd.ErrUnknownSidecar
	}
	dep, err := s.state.DeploymentByID(ctx, deploymentID)
	if errors.Is(err, state.ErrNotFound) {
		return nil, secretd.ErrUnknownSidecar
	}
	if err != nil {
		return nil, fmt.Errorf("secretpg: deployment: %w", err)
	}
	if dep.AppID != appID {
		return nil, secretd.ErrUnknownSidecar
	}
	rows, err := s.state.ListDeploymentSidecarEnvReseals(ctx, deploymentID)
	if err != nil {
		return nil, fmt.Errorf("secretpg: sidecar env reseals: %w", err)
	}
	reseals := make([]secretd.SidecarEnvReseal, 0, len(rows))
	for _, r := range rows {
		reseals = append(reseals, secretd.SidecarEnvReseal{SidecarName: r.SidecarName, Key: r.Key,
			SourceSHA256: r.SourceSHA256, Ciphertext: r.Ciphertext})
	}
	return secretd.SidecarCiphertexts(dep.Sidecars, sidecarName, reseals)
}

// AppSecretCiphertext implements secretd.Store: the app's own row only.
func (s *Store) AppSecretCiphertext(ctx context.Context, appID, scope, key string) ([]byte, error) {
	app, err := pgUUID(appID)
	if err != nil {
		return nil, secretd.ErrUnknownSecret
	}
	ct, err := s.q.AppSecretCiphertext(ctx, s.db, sqlc.AppSecretCiphertextParams{AppID: app, Scope: scope, Key: key})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, secretd.ErrUnknownSecret
	}
	if err != nil {
		return nil, fmt.Errorf("secretpg: app secret: %w", err)
	}
	return ct, nil
}

// LogDrainHeader implements secretd.Store: a drain of appID only. A drain
// with no header is ErrUnknownDrain too: there is nothing to open.
func (s *Store) LogDrainHeader(ctx context.Context, appID, drainID string) ([]byte, error) {
	app, err := pgUUID(appID)
	if err != nil {
		return nil, secretd.ErrUnknownDrain
	}
	drain, err := pgUUID(drainID)
	if err != nil {
		return nil, secretd.ErrUnknownDrain
	}
	sealed, err := s.q.LogDrainHeaderSealed(ctx, s.db, sqlc.LogDrainHeaderSealedParams{ID: drain, AppID: app})
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && len(sealed) == 0) {
		return nil, secretd.ErrUnknownDrain
	}
	if err != nil {
		return nil, fmt.Errorf("secretpg: log drain header: %w", err)
	}
	return sealed, nil
}

var _ secretd.ConsumerCredentialStore = (*Store)(nil)

// ConsumerCredential implements secretd.ConsumerCredentialStore: an active
// consumer's value for one field of appID (ADR-20261206150000).
func (s *Store) ConsumerCredential(ctx context.Context, appID, consumerID, name string) (string, []byte, error) {
	app, err := pgUUID(appID)
	if err != nil {
		return "", nil, secretd.ErrUnknownConsumerCredential
	}
	consumer, err := pgUUID(consumerID)
	if err != nil {
		return "", nil, secretd.ErrUnknownConsumerCredential
	}
	row, err := s.q.ConsumerCredentialSealed(ctx, s.db, sqlc.ConsumerCredentialSealedParams{ConsumerID: consumer, Name: name, AppID: app})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil, secretd.ErrUnknownConsumerCredential
	}
	if err != nil {
		return "", nil, fmt.Errorf("secretpg: consumer credential: %w", err)
	}
	return row.AccountID, row.SealedValue, nil
}

// EdgeHeaderSecret implements secretd.Store: a value of appID that one of
// appID's headers rules references.
func (s *Store) EdgeHeaderSecret(ctx context.Context, appID, secretID string) ([]byte, error) {
	app, err := pgUUID(appID)
	if err != nil {
		return nil, secretd.ErrUnknownEdgeHeaderSecret
	}
	id, err := pgUUID(secretID)
	if err != nil {
		return nil, secretd.ErrUnknownEdgeHeaderSecret
	}
	sealed, err := s.q.EdgeHeaderSecretSealed(ctx, s.db, sqlc.EdgeHeaderSecretSealedParams{ID: id, AppID: app})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, secretd.ErrUnknownEdgeHeaderSecret
	}
	if err != nil {
		return nil, fmt.Errorf("secretpg: edge header secret: %w", err)
	}
	return sealed, nil
}

// RegistryCredential implements secretd.Store: appID's own credential for
// registry.
func (s *Store) RegistryCredential(ctx context.Context, appID, registry string) (string, []byte, error) {
	app, err := pgUUID(appID)
	if err != nil || registry == "" {
		return "", nil, secretd.ErrUnknownRegistryCredential
	}
	row, err := s.q.RegistryCredentialSealed(ctx, s.db, sqlc.RegistryCredentialSealedParams{AppID: app, Registry: registry})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil, secretd.ErrUnknownRegistryCredential
	}
	if err != nil {
		return "", nil, fmt.Errorf("secretpg: registry credential: %w", err)
	}
	return row.Username, row.PasswordEncrypted, nil
}

// ProjectRegistryCredential implements secretd.RegistryCheckStore.
func (s *Store) ProjectRegistryCredential(ctx context.Context, accountID, projectID, registry string) (string, []byte, error) {
	account, aerr := pgUUID(accountID)
	project, perr := pgUUID(projectID)
	if aerr != nil || perr != nil || registry == "" {
		return "", nil, secretd.ErrUnknownRegistryCredential
	}
	row, err := s.q.ProjectRegistryCredentialSealed(ctx, s.db, sqlc.ProjectRegistryCredentialSealedParams{AccountID: account, ProjectID: project, Registry: registry})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil, secretd.ErrUnknownRegistryCredential
	}
	if err != nil {
		return "", nil, fmt.Errorf("secretpg: project registry credential: %w", err)
	}
	return row.Username, row.PasswordEncrypted, nil
}

// PreparesImage implements secretd.Store.
func (s *Store) PreparesImage(ctx context.Context, appID, nodeName string, since time.Time) (bool, error) {
	app, perr := pgUUID(appID)
	if perr != nil || nodeName == "" {
		return false, nil //nolint:nilerr // a malformed app id prepares nothing
	}
	ok, err := s.q.NodePreparesAppImage(ctx, s.db, sqlc.NodePreparesAppImageParams{AppID: app, NodeName: nodeName,
		Since: pgtype.Timestamptz{Time: since, Valid: true}})
	if err != nil {
		return false, fmt.Errorf("secretpg: image preparation: %w", err)
	}
	return ok, nil
}

// NodePreparesAccountImage implements secretd.StorageGrantStore.
func (s *Store) NodePreparesAccountImage(ctx context.Context, appID, nodeName string, since time.Time) (bool, error) {
	app, perr := pgUUID(appID)
	if perr != nil || nodeName == "" {
		return false, nil //nolint:nilerr // a malformed app id prepares nothing
	}
	ok, err := s.q.NodePreparesAccountImage(ctx, s.db, sqlc.NodePreparesAccountImageParams{AppID: app, NodeName: nodeName,
		Since: pgtype.Timestamptz{Time: since, Valid: true}})
	if err != nil {
		return false, fmt.Errorf("secretpg: account image preparation: %w", err)
	}
	return ok, nil
}

// JobRegistryCredential implements secretd.Store.
func (s *Store) JobRegistryCredential(ctx context.Context, jobID, registry string) (string, []byte, error) {
	job, err := pgUUID(jobID)
	if err != nil || registry == "" {
		return "", nil, secretd.ErrUnknownRegistryCredential
	}
	row, err := s.q.JobRegistryCredentialSealed(ctx, s.db, sqlc.JobRegistryCredentialSealedParams{JobID: job, Registry: registry})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil, secretd.ErrUnknownRegistryCredential
	}
	if err != nil {
		return "", nil, fmt.Errorf("secretpg: job registry credential: %w", err)
	}
	return row.Username, row.PasswordEncrypted, nil
}

// JobMaterializationLease implements secretd.Store.
func (s *Store) JobMaterializationLease(ctx context.Context, jobID string) (string, time.Time, error) {
	job, err := pgUUID(jobID)
	if err != nil {
		return "", time.Time{}, secretd.ErrUnknownJob
	}
	row, err := s.q.JobMaterializationLease(ctx, s.db, job)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", time.Time{}, secretd.ErrUnknownJob
	}
	if err != nil {
		return "", time.Time{}, fmt.Errorf("secretpg: job lease: %w", err)
	}
	return row.Owner, row.Until.Time, nil
}

// BuildRunner implements secretd.Store.
func (s *Store) BuildRunner(ctx context.Context, buildID string) (secretd.BuildRun, error) {
	build, err := pgUUID(buildID)
	if err != nil {
		return secretd.BuildRun{}, secretd.ErrUnknownBuild
	}
	row, err := s.q.BuildRunner(ctx, s.db, build)
	if errors.Is(err, pgx.ErrNoRows) {
		return secretd.BuildRun{}, secretd.ErrUnknownBuild
	}
	if err != nil {
		return secretd.BuildRun{}, fmt.Errorf("secretpg: build runner: %w", err)
	}
	var options *api.DockerfileBuildOptions
	if err := json.Unmarshal(row.DockerfileBuild, &options); err != nil {
		return secretd.BuildRun{}, fmt.Errorf("secretpg: build options: %w", err)
	}
	return secretd.BuildRun{
		AppID:         uuid.UUID(row.AppID.Bytes).String(),
		Running:       row.Status == "running",
		StartedAt:     row.StartedAt.Time,
		Node:          row.BuilderNodeName,
		ScopeRecorded: row.ScopeRecorded,
		Scope:         row.BuildRegistryScope,
		Secrets:       options.SecretNames(),
	}, nil
}

// RecordJobOpen implements secretd.Store.
func (s *Store) RecordJobOpen(ctx context.Context, nodeID, jobID, via string) error {
	job, err := pgUUID(jobID)
	if err != nil {
		return err
	}
	node, err := pgUUID(nodeID)
	if err != nil {
		return err
	}
	if err := s.q.InsertJobSecretOpenAudit(ctx, s.db, sqlc.InsertJobSecretOpenAuditParams{NodeID: node, JobID: job, Via: via}); err != nil {
		return fmt.Errorf("secretpg: record job open: %w", err)
	}
	return nil
}

// TriggerConfig implements secretd.Store: a trigger of appID only.
func (s *Store) TriggerConfig(ctx context.Context, appID, triggerID string) (string, []byte, error) {
	app, err := pgUUID(appID)
	if err != nil {
		return "", nil, secretd.ErrUnknownTrigger
	}
	trigger, err := pgUUID(triggerID)
	if err != nil {
		return "", nil, secretd.ErrUnknownTrigger
	}
	row, err := s.q.TriggerConfig(ctx, s.db, sqlc.TriggerConfigParams{ID: trigger, AppID: app})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil, secretd.ErrUnknownTrigger
	}
	if err != nil {
		return "", nil, fmt.Errorf("secretpg: trigger config: %w", err)
	}
	return row.Kind, row.Config, nil
}

// DeleteExpiredGrants removes grants that expired before before.
func (s *Store) DeleteExpiredGrants(ctx context.Context, before time.Time) (int64, error) {
	return s.q.DeleteExpiredSecretGrants(ctx, s.db, pgTime(before))
}

var _ secretd.StorageGrantStore = (*Store)(nil)

// DeploymentApp implements secretd.StorageGrantStore.
func (s *Store) DeploymentApp(ctx context.Context, deploymentID string) (string, error) {
	dep, err := pgUUID(deploymentID)
	if err != nil {
		return "", secretd.ErrUnknownDeployment
	}
	app, err := s.q.DeploymentAppID(ctx, s.db, dep)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", secretd.ErrUnknownDeployment
	}
	if err != nil {
		return "", fmt.Errorf("secretpg: deployment app: %w", err)
	}
	return uuid.UUID(app.Bytes).String(), nil
}

// NodeRunsApp implements secretd.StorageGrantStore.
func (s *Store) NodeRunsApp(ctx context.Context, appID, nodeID string) (bool, error) {
	app, aerr := pgUUID(appID)
	node, nerr := pgUUID(nodeID)
	if aerr != nil || nerr != nil {
		return false, nil //nolint:nilerr // a malformed id runs nothing
	}
	ok, err := s.q.NodeRunsApp(ctx, s.db, sqlc.NodeRunsAppParams{AppID: app, NodeID: node})
	if err != nil {
		return false, fmt.Errorf("secretpg: node runs app: %w", err)
	}
	return ok, nil
}

// NodeRunsJob implements secretd.StorageGrantStore.
func (s *Store) NodeRunsJob(ctx context.Context, jobID, nodeID, sandboxBootKey string) (bool, error) {
	job, jerr := pgUUID(jobID)
	node, nerr := pgUUID(nodeID)
	if jerr != nil || nerr != nil {
		return false, nil //nolint:nilerr // a malformed id runs nothing
	}
	ok, err := s.q.NodeRunsJob(ctx, s.db, sqlc.NodeRunsJobParams{JobID: job, NodeID: node, SandboxBootKey: sandboxBootKey})
	if err != nil {
		return false, fmt.Errorf("secretpg: node runs job: %w", err)
	}
	return ok, nil
}

// NodeBuildsSharedImage implements secretd.StorageGrantStore.
func (s *Store) NodeBuildsSharedImage(ctx context.Context, layerID, nodeName string) (bool, error) {
	id, err := pgUUID(layerID)
	if err != nil || nodeName == "" {
		return false, nil //nolint:nilerr // a malformed id is built by no node
	}
	ok, err := s.q.NodeBuildsSharedImage(ctx, s.db, sqlc.NodeBuildsSharedImageParams{ID: id, NodeName: nodeName})
	if err != nil {
		return false, fmt.Errorf("secretpg: node builds shared image: %w", err)
	}
	return ok, nil
}

// NodeRunsSandboxTemplateOf implements secretd.StorageGrantStore.
func (s *Store) NodeRunsSandboxTemplateOf(ctx context.Context, appID, nodeID string) (bool, error) {
	app, err := pgUUID(appID)
	if err != nil || nodeID == "" {
		return false, nil //nolint:nilerr // a malformed id runs nothing
	}
	ok, err := s.q.NodeRunsSandboxTemplateOf(ctx, s.db, sqlc.NodeRunsSandboxTemplateOfParams{AppID: app, NodeID: nodeID})
	if err != nil {
		return false, fmt.Errorf("secretpg: node runs sandbox template: %w", err)
	}
	return ok, nil
}

// SandboxTemplateBootOwner implements secretd.StorageGrantStore.
func (s *Store) SandboxTemplateBootOwner(ctx context.Context, key, nodeID string) (string, error) {
	account, err := s.q.SandboxTemplateBootOwner(ctx, s.db, sqlc.SandboxTemplateBootOwnerParams{StorageKey: key, NodeID: nodeID})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("secretpg: pinned sandbox template placement: %w", err)
	}
	return account, nil
}

// NodeBuildsDeployment implements secretd.StorageGrantStore.
func (s *Store) NodeBuildsDeployment(ctx context.Context, deploymentID, nodeName string, since time.Time) (bool, error) {
	dep, err := pgUUID(deploymentID)
	if err != nil || nodeName == "" {
		return false, nil //nolint:nilerr // a malformed id builds nothing
	}
	ok, err := s.q.NodeBuildsDeployment(ctx, s.db, sqlc.NodeBuildsDeploymentParams{DeploymentID: dep, NodeName: nodeName, Since: pgTime(since)})
	if err != nil {
		return false, fmt.Errorf("secretpg: node builds deployment: %w", err)
	}
	return ok, nil
}

// NodeRunsSandboxOf implements secretd.StorageGrantStore.
func (s *Store) NodeRunsSandboxOf(ctx context.Context, accountID, nodeID string) (bool, error) {
	account, err := pgUUID(accountID)
	if err != nil || nodeID == "" {
		return false, nil //nolint:nilerr // a malformed id runs nothing
	}
	ok, err := s.q.NodeRunsSandboxOf(ctx, s.db, sqlc.NodeRunsSandboxOfParams{AccountID: account, NodeID: nodeID})
	if err != nil {
		return false, fmt.Errorf("secretpg: node runs sandbox: %w", err)
	}
	return ok, nil
}

// NodeWritesSandboxVolumeOf implements secretd.StorageGrantStore.
func (s *Store) NodeWritesSandboxVolumeOf(ctx context.Context, accountID, nodeID string) (bool, error) {
	account, err := pgUUID(accountID)
	if err != nil || nodeID == "" {
		return false, nil //nolint:nilerr // a malformed id writes nothing
	}
	ok, err := s.q.NodeWritesSandboxVolumeOf(ctx, s.db, sqlc.NodeWritesSandboxVolumeOfParams{AccountID: account, NodeID: nodeID})
	if err != nil {
		return false, fmt.Errorf("secretpg: node writes sandbox volume: %w", err)
	}
	return ok, nil
}

// NodeHoldsBrowserProfile implements secretd.StorageGrantStore.
func (s *Store) NodeHoldsBrowserProfile(ctx context.Context, accountID, profileID, nodeID string, write bool) (bool, error) {
	account, aerr := pgUUID(accountID)
	profile, perr := pgUUID(profileID)
	if aerr != nil || perr != nil || nodeID == "" {
		return false, nil //nolint:nilerr // a malformed id holds nothing
	}
	ok, err := s.q.NodeHoldsBrowserProfile(ctx, s.db, sqlc.NodeHoldsBrowserProfileParams{ProfileID: profile, AccountID: account,
		NodeID: nodeID, Write: write})
	if err != nil {
		return false, fmt.Errorf("secretpg: node holds browser profile: %w", err)
	}
	return ok, nil
}

// NodeRunsAgentRunOf implements secretd.StorageGrantStore.
func (s *Store) NodeRunsAgentRunOf(ctx context.Context, accountID, nodeID string) (bool, error) {
	account, err := pgUUID(accountID)
	if err != nil || nodeID == "" {
		return false, nil //nolint:nilerr // a malformed id runs nothing
	}
	ok, err := s.q.NodeRunsAgentRunOf(ctx, s.db, sqlc.NodeRunsAgentRunOfParams{AccountID: account, NodeID: nodeID})
	if err != nil {
		return false, fmt.Errorf("secretpg: node runs agent run: %w", err)
	}
	return ok, nil
}

// NodeRunsAgentImageOf implements secretd.StorageGrantStore.
func (s *Store) NodeRunsAgentImageOf(ctx context.Context, appID, nodeID string) (bool, error) {
	app, err := pgUUID(appID)
	if err != nil || nodeID == "" {
		return false, nil //nolint:nilerr // a malformed id runs nothing
	}
	ok, err := s.q.NodeRunsAgentImageOf(ctx, s.db, sqlc.NodeRunsAgentImageOfParams{AppID: app, NodeID: nodeID})
	if err != nil {
		return false, fmt.Errorf("secretpg: node runs agent image: %w", err)
	}
	return ok, nil
}

// NodeBuildsAgentContextOf implements secretd.StorageGrantStore.
func (s *Store) NodeBuildsAgentContextOf(ctx context.Context, accountID, nodeName string) (bool, error) {
	account, err := pgUUID(accountID)
	if err != nil || nodeName == "" {
		return false, nil //nolint:nilerr // a malformed id builds nothing
	}
	ok, err := s.q.NodeBuildsAgentContextOf(ctx, s.db, sqlc.NodeBuildsAgentContextOfParams{AccountID: account, NodeName: nodeName})
	if err != nil {
		return false, fmt.Errorf("secretpg: node builds agent context: %w", err)
	}
	return ok, nil
}

// NodeBuildsAgentSetupOf implements secretd.StorageGrantStore.
func (s *Store) NodeBuildsAgentSetupOf(ctx context.Context, accountID, nodeName string) (bool, error) {
	account, err := pgUUID(accountID)
	if err != nil || nodeName == "" {
		return false, nil //nolint:nilerr // a malformed id builds nothing
	}
	ok, err := s.q.NodeBuildsAgentSetupOf(ctx, s.db, sqlc.NodeBuildsAgentSetupOfParams{AccountID: account, NodeName: nodeName})
	if err != nil {
		return false, fmt.Errorf("secretpg: node builds agent context: %w", err)
	}
	return ok, nil
}

// RecordStorageGrant implements secretd.StorageGrantStore.
func (s *Store) RecordStorageGrant(ctx context.Context, r secretd.StorageGrantRecord) error {
	node, err := pgUUID(r.NodeID)
	if err != nil {
		return err
	}
	subject, err := pgUUID(r.SubjectID)
	if err != nil {
		return err
	}
	var app pgtype.UUID
	if r.AppID != "" {
		if app, err = pgUUID(r.AppID); err != nil {
			return err
		}
	}
	if err := s.q.InsertStorageGrantAudit(ctx, s.db, sqlc.InsertStorageGrantAuditParams{NodeID: node, SubjectClass: r.Class,
		SubjectID: subject, AppID: app, Access: r.Access, Objects: int32(r.Objects)}); err != nil { //nolint:gosec // bounded by MaxKeysPerRequest
		return fmt.Errorf("secretpg: record storage grant: %w", err)
	}
	return nil
}

// VerificationLease implements secretd.VerificationLeaseStore.
func (s *Store) VerificationLease(ctx context.Context, deploymentID string) (secretd.VerificationLease, error) {
	dep, err := pgUUID(deploymentID)
	if err != nil {
		return secretd.VerificationLease{}, secretd.ErrUnknownVerificationLease
	}
	row, err := s.q.VerificationLease(ctx, s.db, dep)
	if errors.Is(err, pgx.ErrNoRows) {
		return secretd.VerificationLease{}, secretd.ErrUnknownVerificationLease
	}
	if err != nil {
		return secretd.VerificationLease{}, fmt.Errorf("secretpg: verification lease: %w", err)
	}
	return secretd.VerificationLease{
		AppID:     uuid.UUID(row.AppID.Bytes).String(),
		NodeName:  row.NodeName,
		ExpiresAt: row.ExpiresAt.Time,
		Status:    row.Status,
		Scope:     row.Scope,
		Contract:  row.Contract,

		ProbeSecret: row.ProbeSecret,
	}, nil
}

var _ secretd.VerificationLeaseStore = (*Store)(nil)
