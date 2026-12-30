package state

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
	"github.com/onebox-faas/faas/pkg/workpolicy"
)

// ErrCommitQueueUnavailable means a changes source's app has no enabled,
// shared queue binding named by the source. The relay retries: changes wait
// in the customer's outbox until the worker that declares it is deployed
// (ADR-20261112140000 §3).
var ErrCommitQueueUnavailable = errors.New("state: commit changes queue binding unavailable")

// ErrCommitChangesDatabaseReplacement means an existing source already has a fixed database.
var ErrCommitChangesDatabaseReplacement = errors.New("state: cannot replace a bound Postgres Changes database")

// ErrCommitChangesInstallRequired means capture has no installed relay login.
var ErrCommitChangesInstallRequired = errors.New("state: Postgres Changes capture requires installation")

// ErrCommitChangesDeploymentStale means the deployment cannot configure live capture.
var ErrCommitChangesDeploymentStale = errors.New("state: Postgres Changes deployment is no longer current")

// CommitChangesConfig is a changes source's declared delivery and capture
// (ADR-20261112140000). QueueName is empty for every other Commit source.
type CommitChangesConfig struct {
	QueueName         string                       `json:"queue_name,omitempty"`
	Feeds             json.RawMessage              `json:"feeds,omitempty"`
	ManagedDatabaseID string                       `json:"managed_database_id,omitempty"`
	PollIntervalMS    int                          `json:"poll_interval_ms,omitempty"`
	RestoreSourceID   string                       `json:"-"`
	DeploymentID      string                       `json:"-"`
	CaptureID         string                       `json:"capture_id,omitempty"`
	PendingInstall    *CommitChangesPendingInstall `json:"pending_install,omitempty"`
	// Connected reports whether a relay connection has been sealed.
	Connected bool `json:"connected"`
}

// CommitChangesPendingInstall is a self-managed configuration awaiting an
// activation after it has been installed in the customer database.
type CommitChangesPendingInstall struct {
	DeploymentID   string          `json:"deployment_id,omitempty"`
	CaptureID      string          `json:"capture_id"`
	QueueName      string          `json:"queue_name"`
	Feeds          json.RawMessage `json:"feeds"`
	PollIntervalMS int             `json:"poll_interval_ms"`
}

// IsChanges reports whether the source delivers row changes to a queue.
func (c CommitChangesConfig) IsChanges() bool { return c.QueueName != "" }

// CommitChangesStore is the narrow surface apid uses to manage changes
// sources; it is deliberately not part of Store.
type CommitChangesStore interface {
	ConfigureCommitChangesSource(ctx context.Context, account, app, name string, cfg CommitChangesConfig, install CommitChangesInstall) error
	CommitChangesSourceForApp(ctx context.Context, account, app string) (CommitSource, CommitChangesConfig, error)
	SetCommitSourceConnection(ctx context.Context, account, id string, blob []byte) error
	CompleteCommitChangesInstall(ctx context.Context, account, source, captureID string, blob []byte) error
	UninstallCommitChangesSource(ctx context.Context, account, app string, remove CommitChangesRemove) error
	ReconcileMissingCommitChanges(ctx context.Context, account, app, deployment string, remove CommitChangesRemove) error
	CommitChangesQueueBound(ctx context.Context, account, app, queue string) (bool, error)
}

// CommitChangesInstall installs the managed database configuration and returns
// a sealed replacement credential, or nil when it retains the current login.
type CommitChangesInstall func(ctx context.Context, sourceID string, preserveLogin bool, captureID string) ([]byte, error)

// CommitChangesRemove removes capture for the source currently being uninstalled.
type CommitChangesRemove func(ctx context.Context, sourceID, databaseID string) error

const insertCommitChangesSource = `INSERT INTO commit_sources(account_id, app_id, name, queue_name, changes_feeds, managed_database_id, poll_interval_ms, enabled)
 SELECT $1::uuid, id, $3, $4, $5::jsonb, NULLIF($6, '')::uuid, $7, $8 FROM apps WHERE id = $2::uuid AND account_id = $1::uuid AND status<>'deleted'`

func validCommitChangesConfig(cfg CommitChangesConfig) bool {
	return cfg.IsChanges() && len(cfg.Feeds) > 0 && cfg.PollIntervalMS >= 1000 && cfg.PollIntervalMS <= 600000
}

// lockCommitChangesDeployment serializes with cancellation and same-scope
// supersession. Both production scopes share the app's capture configuration.
// Clearing a superseded release hides its history but preserves the capture
// intent that the currently serving production release may still inherit.
func lockCommitChangesDeployment(ctx context.Context, tx pgx.Tx, app, deployment string, stagedActivation bool) error {
	// Match deployment creation's app-then-deployment lock order. A source
	// reservation can take a foreign-key lock on the app after this check.
	var current bool
	err := tx.QueryRow(ctx, `SELECT true FROM apps WHERE id=$1 AND status<>'deleted' FOR KEY SHARE`, app).Scan(&current)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrCommitChangesDeploymentStale
	}
	if err != nil {
		return err
	}
	err = tx.QueryRow(ctx, `SELECT true FROM deployments d
 WHERE d.id=$1 AND d.app_id=$2 AND d.scope IN ('','default','production')
 AND `+commitChangesParticipatingProduction+`
 AND `+productionServingCommitChanges+`
 AND (NOT $3::boolean OR d.commit_changes_reconciled_at IS NOT NULL)
 AND `+latestCommitChangesDeployment+`
 FOR UPDATE OF d`, deployment, app, stagedActivation).Scan(&current)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrCommitChangesDeploymentStale
	}
	return err
}

// ConfigureCommitChangesSource stages self-managed capture and activates
// managed capture after installation while holding the source lock.
func (s *PgStore) ConfigureCommitChangesSource(ctx context.Context, account, app, name string, cfg CommitChangesConfig, install CommitChangesInstall) error {
	if !validCommitChangesConfig(cfg) || (cfg.ManagedDatabaseID != "") != (install != nil) {
		return ErrInvalidArgument
	}
	if cfg.RestoreSourceID != "" {
		id, err := uuid.Parse(cfg.RestoreSourceID)
		if err != nil || id == uuid.Nil {
			return ErrInvalidArgument
		}
		cfg.RestoreSourceID = id.String()
	}
	reserve := func(db sqlc.DBTX) error {
		_, err := db.Exec(ctx, insertCommitChangesSource+`
 ON CONFLICT (account_id, name) DO NOTHING`, account, app, name, cfg.QueueName, []byte(cfg.Feeds),
			cfg.ManagedDatabaseID, cfg.PollIntervalMS, false)
		return mapErr(err)
	}
	if cfg.RestoreSourceID == "" {
		// Reserve the ID in its own transaction before changing capture.
		// A customer commit can succeed even when activation fails.
		if cfg.DeploymentID == "" {
			if err := reserve(s.pool); err != nil {
				return err
			}
		} else {
			reservation, err := s.pool.Begin(ctx)
			if err != nil {
				return err
			}
			defer func() { _ = reservation.Rollback(ctx) }()
			// This insert may need account and app foreign-key locks. Take
			// the account first, as queue admission does.
			if _, err := reservation.Exec(ctx, `SELECT 1 FROM accounts WHERE id=$1::uuid FOR KEY SHARE`, account); err != nil {
				return err
			}
			if err := lockCommitChangesDeployment(ctx, reservation, app, cfg.DeploymentID, false); err != nil {
				return err
			}
			if err := reserve(reservation); err != nil {
				return err
			}
			if err := reservation.Commit(ctx); err != nil {
				return err
			}
		}
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// Lock the logical source even while two requests are creating its first row.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('commit-changes/' || $1::uuid::text || '/' || $2::text,0))`, account, name); err != nil {
		return err
	}
	bindings, err := lockCommitChangesQueueBindings(ctx, tx, account, app, cfg.DeploymentID)
	if err != nil {
		return err
	}
	if cfg.DeploymentID != "" {
		if err := lockCommitChangesDeployment(ctx, tx, app, cfg.DeploymentID, false); err != nil {
			return err
		}
		var reconciled bool
		if err := tx.QueryRow(ctx, `SELECT commit_changes_reconciled_at IS NOT NULL FROM deployments WHERE id=$1::uuid`, cfg.DeploymentID).Scan(&reconciled); err != nil {
			return err
		}
		if reconciled {
			return nil
		}
	}
	if cfg.RestoreSourceID != "" {
		if err := restoreCommitChangesSource(ctx, tx, account, app, name, cfg); err != nil {
			return err
		}
	}
	var source, previousDatabase, status, captureID string
	var enabled, connected, sameConfig, pendingInstall, manifestPaused, operatorPaused bool
	err = tx.QueryRow(ctx, `SELECT id::text,COALESCE(managed_database_id::text,''),relay_status,enabled,sealed_connection IS NOT NULL,COALESCE(changes_capture_id::text,''),
 COALESCE(queue_name=$3 AND changes_feeds=$4::jsonb AND COALESCE(managed_database_id::text,'')=$5 AND poll_interval_ms=$6,false),
 changes_pending_install IS NOT NULL,changes_manifest_paused,changes_operator_paused
 FROM commit_sources WHERE account_id=$1::uuid AND name=$2 AND app_id=$7::uuid AND queue_name IS NOT NULL FOR UPDATE`,
		account, name, cfg.QueueName, []byte(cfg.Feeds), cfg.ManagedDatabaseID, cfg.PollIntervalMS, app).
		Scan(&source, &previousDatabase, &status, &enabled, &connected, &captureID, &sameConfig, &pendingInstall, &manifestPaused, &operatorPaused)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	// Even an inactive declaration may already have a customer-side binding
	// if installation succeeded and the credential write was interrupted.
	if err == nil && previousDatabase != cfg.ManagedDatabaseID {
		return ErrCommitChangesDatabaseReplacement
	}
	// A release can retain its working self-managed installation without
	// asking for an owner connection. An in-flight install may already have
	// changed the customer's marker, so it still needs explicit completion.
	if install == nil && cfg.DeploymentID != "" && sameConfig && !pendingInstall && connected && captureID != "" &&
		(enabled || manifestPaused || operatorPaused) && status != "credential_unavailable" && status != "source_binding_unqualified" {
		if _, err := tx.Exec(ctx, `UPDATE commit_sources SET changes_manifest_managed=true,changes_manifest_paused=false
 WHERE account_id=$1::uuid AND app_id=$2::uuid AND name=$3`, account, app, name); err != nil {
			return err
		}
		if manifestPaused && !operatorPaused {
			if err := sqlc.New().SetCommitSourceEnabled(ctx, tx, sqlc.SetCommitSourceEnabledParams{AccountID: account, SourceID: source, Enabled: true}); err != nil {
				return err
			}
		}
		if err := s.applyCommitChangesQueueBindings(ctx, tx, account, app, cfg.DeploymentID, bindings); err != nil {
			return err
		}
		if err := markCommitChangesDeploymentReconciled(ctx, tx, cfg.DeploymentID); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}
	if install == nil {
		pending := CommitChangesPendingInstall{DeploymentID: cfg.DeploymentID, QueueName: cfg.QueueName, Feeds: cfg.Feeds, PollIntervalMS: cfg.PollIntervalMS}
		desired, err := json.Marshal(pending)
		if err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE commit_sources
 SET changes_pending_install = CASE
 WHEN NULLIF(changes_pending_install->>'capture_id','') IS NOT NULL
 AND changes_pending_install - 'capture_id' - 'deployment_id' = $4::jsonb - 'capture_id' - 'deployment_id'
 THEN $4::jsonb || jsonb_build_object('capture_id',changes_pending_install->'capture_id')
 ELSE $4::jsonb || jsonb_build_object('capture_id',gen_random_uuid()) END,
 changes_manifest_managed=$5
 WHERE account_id=$1::uuid AND app_id=$2::uuid AND name=$3 AND queue_name IS NOT NULL AND managed_database_id IS NULL`,
			account, app, name, desired, cfg.DeploymentID != "")
		if err != nil {
			return mapErr(err)
		}
		if tag.RowsAffected() == 0 {
			return ErrConflict
		}
		if err := markCommitChangesDeploymentReconciled(ctx, tx, cfg.DeploymentID); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}
	src, err := upsertCommitChangesSource(ctx, tx, account, app, name, cfg)
	if err != nil {
		return err
	}
	// Keep a working login on a database already connected to this source.
	preserve := connected && (enabled || operatorPaused) && status != "credential_unavailable"
	previousCapture := captureID
	if !sameConfig || !preserve || captureID == "" {
		captureID = uuid.NewString()
	}
	if err := s.applyCommitChangesQueueBindings(ctx, tx, account, app, cfg.DeploymentID, bindings); err != nil {
		return err
	}
	connection, err := install(ctx, src.ID, preserve, captureID)
	if err != nil {
		return err
	}
	if !preserve && len(connection) == 0 {
		return ErrInvalidArgument
	}
	replaceConnection := len(connection) != 0
	if captureID != previousCapture || !enabled || replaceConnection || status == "source_binding_unqualified" {
		_, err = tx.Exec(ctx, `UPDATE commit_sources
 SET enabled=NOT changes_operator_paused,sealed_connection=CASE WHEN $3 THEN $4::bytea ELSE sealed_connection END,
 changes_capture_id=$5::uuid,changes_manifest_managed=$6,
 credential_revision=credential_revision+1,relay_status='unconfigured',
 relay_next_poll_at='-infinity',relay_poll_backoff_ms=0,relay_poll_token=NULL,
 last_checked_at=NULL,pending_events=NULL,blocked_events=NULL,oldest_pending_at=NULL,
 cleanup_eligible_events=NULL,cleanup_observed_at=NULL
 WHERE account_id=$1::uuid AND id=$2::uuid`, account, src.ID, replaceConnection, connection, captureID, cfg.DeploymentID != "")
		if err != nil {
			return err
		}
	} else if _, err := tx.Exec(ctx, `UPDATE commit_sources SET changes_manifest_managed=$3 WHERE account_id=$1::uuid AND id=$2::uuid
 AND changes_manifest_managed IS DISTINCT FROM $3`, account, src.ID, cfg.DeploymentID != ""); err != nil {
		return err
	}
	if err := markCommitChangesDeploymentReconciled(ctx, tx, cfg.DeploymentID); err != nil {
		return err
	}

	return tx.Commit(ctx)
}

// CompleteCommitChangesInstall promotes only the configuration whose capture
// marker the owner has already committed. Its connection switches atomically.
func (s *PgStore) CompleteCommitChangesInstall(ctx context.Context, account, source, captureID string, blob []byte) error {
	id, err := uuid.Parse(captureID)
	if err != nil || id == uuid.Nil || len(blob) > 16384 {
		return ErrInvalidArgument
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var app, deployment string
	err = tx.QueryRow(ctx, `SELECT app_id::text,COALESCE(changes_pending_install->>'deployment_id','')
 FROM commit_sources WHERE account_id=$1::uuid AND id=$2::uuid AND app_id IS NOT NULL
 AND changes_pending_install->>'capture_id'=$3::uuid::text`, account, source, id.String()).Scan(&app, &deployment)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	bindings, err := lockCommitChangesQueueBindings(ctx, tx, account, app, deployment)
	if err != nil {
		return err
	}
	if deployment != "" {
		// A nonparticipating deployment may supersede the original's build
		// without replacing this already staged capture. The marker must
		// still match when the UPDATE below promotes it.
		if err := lockCommitChangesDeployment(ctx, tx, app, deployment, true); err != nil {
			return err
		}
	}
	tag, err := tx.Exec(ctx, `UPDATE commit_sources
 SET queue_name=COALESCE(changes_pending_install->>'queue_name',queue_name),
 changes_feeds=COALESCE(changes_pending_install->'feeds',changes_feeds),
 poll_interval_ms=COALESCE((changes_pending_install->>'poll_interval_ms')::integer,poll_interval_ms),
 changes_capture_id=$3::uuid,changes_pending_install=NULL,changes_manifest_paused=false,enabled=NOT changes_operator_paused,
 sealed_connection=COALESCE(NULLIF($4::bytea,''::bytea),sealed_connection),
 credential_revision=credential_revision+1,relay_status='unconfigured',
 relay_next_poll_at='-infinity',relay_poll_backoff_ms=0,relay_poll_token=NULL,
 last_checked_at=NULL,pending_events=NULL,blocked_events=NULL,oldest_pending_at=NULL,
 cleanup_eligible_events=NULL,cleanup_observed_at=NULL
 WHERE account_id=$1::uuid AND id=$2::uuid AND app_id IS NOT NULL AND queue_name IS NOT NULL
 AND managed_database_id IS NULL AND (sealed_connection IS NOT NULL OR octet_length($4::bytea)>0)
 AND (changes_pending_install->>'capture_id'=$3::uuid::text OR
      (changes_pending_install IS NULL AND NOT changes_manifest_paused AND changes_capture_id=$3::uuid AND (enabled OR changes_operator_paused)))`,
		account, source, id.String(), blob)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrConflict
	}
	if err := s.applyCommitChangesQueueBindings(ctx, tx, account, app, deployment, bindings); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// restoreCommitChangesSource reattaches a purged app's source to a replacement
// in the same account, keeping the customer binding and receipt identities.
func restoreCommitChangesSource(ctx context.Context, tx pgx.Tx, account, app, name string, cfg CommitChangesConfig) error {
	if cfg.ManagedDatabaseID != "" {
		// Release a failed installation reservation in the same transaction as
		// restore. The installer must confirm the original customer binding
		// before this change can commit, so a live binding is never discarded.
		if _, err := tx.Exec(ctx, `DELETE FROM commit_sources s
 WHERE s.account_id=$1::uuid AND s.app_id=$2::uuid AND s.name=$3
 AND s.id<>$4::uuid AND s.managed_database_id=$5::uuid AND s.queue_name IS NOT NULL
 AND NOT s.enabled AND s.sealed_connection IS NULL AND s.last_checked_at IS NULL
 AND NOT EXISTS (SELECT 1 FROM commit_receipts r WHERE r.account_id=s.account_id AND r.source_id=s.id)`,
			account, app, name, cfg.RestoreSourceID, cfg.ManagedDatabaseID); err != nil {
			return mapErr(err)
		}
	}
	tag, err := tx.Exec(ctx, `UPDATE commit_sources s SET app_id=a.id, name=$4
 FROM apps a WHERE a.id=$2::uuid AND a.account_id=$1::uuid AND a.status<>'deleted'
 AND s.account_id=a.account_id AND s.id=$3::uuid AND s.queue_name IS NOT NULL
 AND s.managed_database_id IS NOT DISTINCT FROM NULLIF($5,'')::uuid
 AND (s.app_id IS NULL OR (s.app_id=a.id AND s.name=$4))`,
		account, app, cfg.RestoreSourceID, name, cfg.ManagedDatabaseID)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrConflict
	}
	return nil
}

// UninstallCommitChangesSource persists the pause before touching the customer
// database. A successor can supersede the pause while cleanup is waiting, but
// cannot install new capture while the matching cleanup holds the source lock.
func (s *PgStore) UninstallCommitChangesSource(ctx context.Context, account, app string, remove CommitChangesRemove) error {
	return s.uninstallCommitChangesSource(ctx, account, app, "", remove)
}

// ReconcileMissingCommitChanges stops capture previously owned by a production manifest.
func (s *PgStore) ReconcileMissingCommitChanges(ctx context.Context, account, app, deployment string, remove CommitChangesRemove) error {
	if deployment == "" {
		return ErrInvalidArgument
	}
	return s.uninstallCommitChangesSource(ctx, account, app, deployment, remove)
}

func (s *PgStore) uninstallCommitChangesSource(ctx context.Context, account, app, deployment string, remove CommitChangesRemove) error {
	var id, database string
	var revision int64
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	bindings, err := lockCommitChangesQueueBindings(ctx, tx, account, app, deployment)
	if err != nil {
		return err
	}
	if deployment != "" {
		if err := lockCommitChangesDeployment(ctx, tx, app, deployment, false); err != nil {
			return err
		}
	}
	if err := s.applyCommitChangesQueueBindings(ctx, tx, account, app, deployment, bindings); err != nil {
		return err
	}
	// A manifest retirement leaves self-managed triggers alone. Keep a
	// known installation behind the disabled source so a rollback can reuse
	// it. Explicit uninstall and ambiguous installations discard it.
	err = tx.QueryRow(ctx, `WITH retiring AS (
 SELECT id, ($3::boolean AND managed_database_id IS NULL AND (enabled OR changes_manifest_paused OR changes_operator_paused)
   AND changes_pending_install IS NULL AND changes_capture_id IS NOT NULL AND sealed_connection IS NOT NULL
   AND relay_status NOT IN ('credential_unavailable','source_binding_unqualified')) AS keep_installation
 FROM commit_sources WHERE account_id=$1::uuid AND app_id=$2::uuid AND queue_name IS NOT NULL
 AND (NOT $3::boolean OR changes_manifest_managed) FOR UPDATE
 ) UPDATE commit_sources s
 SET enabled=false, credential_revision=s.credential_revision+1, relay_poll_token=NULL,
 sealed_connection=CASE WHEN retiring.keep_installation THEN s.sealed_connection END,
 changes_pending_install=NULL,
 changes_capture_id=CASE WHEN retiring.keep_installation THEN s.changes_capture_id END,
 changes_manifest_paused=retiring.keep_installation
 FROM retiring WHERE s.id=retiring.id
 RETURNING s.id::text, COALESCE(s.managed_database_id::text,''), s.credential_revision`, account, app, deployment != "").
		Scan(&id, &database, &revision)
	if errors.Is(err, pgx.ErrNoRows) {
		return tx.Commit(ctx)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil || database == "" || remove == nil {
		return err
	}
	cleanup, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = cleanup.Rollback(ctx) }()
	err = cleanup.QueryRow(ctx, `SELECT id::text FROM commit_sources
 WHERE account_id=$1::uuid AND app_id=$2::uuid AND id=$3::uuid AND NOT enabled
   AND managed_database_id=$4::uuid AND credential_revision=$5 FOR UPDATE`, account, app, id, database, revision).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := remove(ctx, id, database); err != nil {
		return err
	}
	return cleanup.Commit(ctx)
}

// UpsertCommitChangesSource creates the app's changes source, or replaces the
// declared configuration of the one it has. name is unique per account; a
// name held by another app or by a non-changes source conflicts, as does a
// second changes source for the app under another name.
func (s *PgStore) UpsertCommitChangesSource(ctx context.Context, account, app, name string, cfg CommitChangesConfig) (CommitSource, error) {
	return upsertCommitChangesSource(ctx, s.pool, account, app, name, cfg)
}

func upsertCommitChangesSource(ctx context.Context, db sqlc.DBTX, account, app, name string, cfg CommitChangesConfig) (CommitSource, error) {
	if !validCommitChangesConfig(cfg) {
		return CommitSource{}, ErrInvalidArgument
	}
	src := CommitSource{AccountID: account, AppID: app, Name: name, Destination: "operation", ContractVersion: 1}
	err := db.QueryRow(ctx, insertCommitChangesSource+`
 ON CONFLICT (account_id, name) DO UPDATE SET queue_name = excluded.queue_name, changes_feeds = excluded.changes_feeds,
   relay_next_poll_at = CASE WHEN commit_sources.poll_interval_ms <> excluded.poll_interval_ms AND commit_sources.relay_poll_token IS NULL
     THEN COALESCE(commit_sources.last_checked_at + (excluded.poll_interval_ms + commit_sources.relay_poll_backoff_ms)*interval '1 millisecond', '-infinity'::timestamptz)
     ELSE commit_sources.relay_next_poll_at END,
   managed_database_id = excluded.managed_database_id, poll_interval_ms = excluded.poll_interval_ms
 WHERE commit_sources.app_id = excluded.app_id AND commit_sources.queue_name IS NOT NULL
   AND commit_sources.managed_database_id IS NOT DISTINCT FROM excluded.managed_database_id
 RETURNING id::text, enabled`, account, app, name, cfg.QueueName, []byte(cfg.Feeds), cfg.ManagedDatabaseID, cfg.PollIntervalMS, true).Scan(&src.ID, &src.Enabled)
	if errors.Is(err, pgx.ErrNoRows) {
		var appExists bool
		if lookupErr := db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM apps WHERE id = $1::uuid AND account_id = $2::uuid)`, app, account).Scan(&appExists); lookupErr != nil {
			return CommitSource{}, lookupErr
		}
		if !appExists {
			return CommitSource{}, ErrNotFound
		}
		return CommitSource{}, ErrConflict
	}
	return src, mapErr(err)
}

// CommitChangesSourceForApp returns the app's changes source.
func (s *PgStore) CommitChangesSourceForApp(ctx context.Context, account, app string) (CommitSource, CommitChangesConfig, error) {
	var src CommitSource
	var cfg CommitChangesConfig
	var feeds, pending []byte
	err := s.pool.QueryRow(ctx, `SELECT id::text, app_id::text, name, enabled, relay_status, last_checked_at, pending_events, blocked_events, oldest_pending_at,
 queue_name, changes_feeds, COALESCE(managed_database_id::text, ''), poll_interval_ms, sealed_connection IS NOT NULL,
 CASE WHEN changes_manifest_paused THEN '' ELSE COALESCE(changes_capture_id::text,'') END,changes_pending_install
 FROM commit_sources WHERE account_id = $1::uuid AND app_id = $2::uuid AND queue_name IS NOT NULL`, account, app).Scan(
		&src.ID, &src.AppID, &src.Name, &src.Enabled, &src.RelayStatus, &src.LastCheckedAt, &src.PendingEvents, &src.BlockedEvents, &src.OldestPendingAt,
		&cfg.QueueName, &feeds, &cfg.ManagedDatabaseID, &cfg.PollIntervalMS, &cfg.Connected, &cfg.CaptureID, &pending)
	if err != nil {
		return CommitSource{}, CommitChangesConfig{}, mapErr(err)
	}
	src.AccountID, src.Destination, src.ContractVersion = account, "operation", 1
	cfg.Feeds = json.RawMessage(feeds)
	if len(pending) != 0 {
		if err := json.Unmarshal(pending, &cfg.PendingInstall); err != nil {
			return CommitSource{}, CommitChangesConfig{}, err
		}
	}
	return src, cfg, nil
}

const (
	commitChangesReceiptLimit = 1_000_000
	commitChangesReceiptBytes = 1 << 30
)

// CommitChangesCaptureActivated reports whether a stamped event came from a
// capture installation that became live. History survives pausing and reattachment.
func (s *PgStore) CommitChangesCaptureActivated(ctx context.Context, account, source, capture string) (bool, error) {
	var activated bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM commit_changes_activated_captures c
 JOIN commit_sources s ON s.id=c.source_id WHERE s.account_id=$1::uuid AND c.source_id=$2::uuid AND c.capture_id=$3::uuid)`,
		account, source, capture).Scan(&activated)
	return activated, err
}

// AcceptCommitChange accepts one captured row change of a changes source into
// its app's named queue. Like AcceptCommitEvent, the receipt and the
// invocation commit together and a replayed event returns its original
// receipt; a changed type or payload for the same event conflicts. inv
// carries the app, payload, version and admission caps; the source fixes the
// queue and its binding.
//
// New admissions take the account, app and source locks in that order, then
// the keyed work lane. Receipt-only requests need no app lock.
func (s *PgStore) AcceptCommitChange(ctx context.Context, account, source, event, kind string, data json.RawMessage, inv Invocation, work *CommitChangeWork) (CommitReceipt, error) {
	if _, err := uuid.Parse(event); err != nil {
		return CommitReceipt{}, ErrInvalidArgument
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return CommitReceipt{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	owner := &exclusivePostgresTx{ctx: ctx, db: tx, q: sqlc.New()}
	if err := owner.lockAccount(account); err != nil {
		return CommitReceipt{}, commitAdmissionAccountError(ctx, account, source, exclusiveSQLError(err))
	}
	// An install can hold these locks while using a customer database.
	// Retry this source immediately if either is busy so we release the
	// account admission lock for other apps.
	if inv.AppID != "" && inv.AdmissionMaxPending > 0 && !inv.AdmissionUnlocked {
		var locked string
		err := tx.QueryRow(ctx, `SELECT id::text FROM apps
 WHERE id=$1::uuid AND account_id=$2::uuid AND status<>'deleted' FOR UPDATE NOWAIT`,
			inv.AppID, inv.AccountID).Scan(&locked)
		if err != nil {
			return CommitReceipt{}, mapErr(err)
		}
	}
	var app, queue string
	var enabled bool
	err = tx.QueryRow(ctx, `SELECT COALESCE(app_id::text,''), enabled, COALESCE(queue_name, '') FROM commit_sources
 WHERE account_id = $1::uuid AND id = $2::uuid FOR UPDATE NOWAIT`, account, source).Scan(&app, &enabled, &queue)
	if err != nil {
		return CommitReceipt{}, mapErr(err)
	}
	if err := checkCommitRelayAdmission(ctx, tx, account, source); err != nil {
		return CommitReceipt{}, err
	}
	if queue == "" {
		return CommitReceipt{}, ErrInvalidArgument
	}
	var receipt CommitReceipt
	var matches bool
	err = tx.QueryRow(ctx, `SELECT id::text, source_id::text, event_id::text, invocation_id::text, accepted_at,
 event_type=$4 AND payload=$5::jsonb FROM commit_receipts
 WHERE account_id = $1::uuid AND source_id = $2::uuid AND event_id = $3::uuid`,
		account, source, event, kind, []byte(data)).Scan(&receipt.ID, &receipt.SourceID, &receipt.EventID, &receipt.InvocationID, &receipt.AcceptedAt, &matches)
	if err == nil {
		if !matches {
			return CommitReceipt{}, ErrConflict
		}
		receipt.OperationURL = "/v1/operations/" + receipt.InvocationID
		return receipt, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return CommitReceipt{}, err
	}
	if !enabled || app != inv.AppID || account != inv.AccountID || inv.AdmissionMaxPending < 1 {
		return CommitReceipt{}, ErrInvalidArgument
	}
	inv.Source = InvocationQueue
	inv.QueueName = queue
	inv.ID = uuid.NewString()
	var tenantRequired bool
	if err := tx.QueryRow(ctx, `SELECT platform_tenant_required FROM apps WHERE id = $1::uuid AND account_id = $2::uuid`, app, account).Scan(&tenantRequired); err != nil {
		return CommitReceipt{}, mapErr(err)
	}
	if tenantRequired {
		return CommitReceipt{}, ErrInvalidArgument
	}
	// Only the app-wide (shared) binding: environment-owned queues are out of
	// scope for changes sources.
	err = tx.QueryRow(ctx, `SELECT id::text FROM queue_bindings
 WHERE account_id = $1::uuid AND app_id = $2::uuid AND queue_name = $3
   AND deployment_scope = '' AND enabled AND retired_at IS NULL
 ORDER BY created_at, id LIMIT 1`, account, app, queue).Scan(&inv.QueueBindingID)
	if errors.Is(err, pgx.ErrNoRows) {
		return CommitReceipt{}, ErrCommitQueueUnavailable
	}
	if err != nil {
		return CommitReceipt{}, err
	}
	// The account lock serializes the cap across all of its Changes sources.
	// Existing receipts were already returned above.
	var atCapacity bool
	if err := tx.QueryRow(ctx, `SELECT COALESCE(usage.receipt_count,0)>=COALESCE(limits.receipt_limit,$2)
    OR COALESCE(usage.payload_bytes,0)+octet_length(convert_to($3::jsonb::text,'UTF8'))>COALESCE(limits.payload_bytes_limit,$4)
 FROM (SELECT $1::uuid AS account_id) account
 LEFT JOIN commit_changes_receipt_usage usage USING(account_id)
 LEFT JOIN commit_changes_receipt_limit_overrides limits USING(account_id)`,
		account, commitChangesReceiptLimit, []byte(data), commitChangesReceiptBytes).Scan(&atCapacity); err != nil {
		return CommitReceipt{}, err
	}
	if atCapacity {
		return CommitReceipt{}, ErrCommitReceiptCapacity
	}
	if err := enqueueCommitChange(ctx, tx, inv, work); err != nil {
		if errors.Is(err, ErrQuotaExceeded) {
			return CommitReceipt{}, ErrCommitQueueFull
		}
		return CommitReceipt{}, err
	}
	receipt = CommitReceipt{ID: uuid.NewString(), SourceID: source, EventID: event, InvocationID: inv.ID, OperationURL: "/v1/operations/" + inv.ID}
	err = tx.QueryRow(ctx, `INSERT INTO commit_receipts(id,account_id,source_id,event_id,event_type,payload,invocation_id)
 VALUES ($1::uuid,$2::uuid,$3::uuid,$4::uuid,$5,$6::jsonb,$7::uuid) RETURNING accepted_at`,
		receipt.ID, account, source, event, kind, []byte(data), inv.ID).Scan(&receipt.AcceptedAt)
	if err != nil {
		return CommitReceipt{}, err
	}
	return receipt, tx.Commit(ctx)
}

// CommitChangesQueueBound reports whether the app has the consumer a changes
// source needs: the enabled app-wide binding AcceptCommitChange looks for.
// Without it every change waits in the customer's database.
func (s *PgStore) CommitChangesQueueBound(ctx context.Context, account, app, queue string) (bool, error) {
	var bound bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM queue_bindings
 WHERE account_id = $1::uuid AND app_id = $2::uuid AND queue_name = $3
   AND deployment_scope = '' AND enabled AND retired_at IS NULL)`, account, app, queue).Scan(&bound)
	return bound, mapErr(err)
}

// CommitChangeWork orders a captured change under an app work policy: a
// changes source's row key under the built-in ordered policy
// (ADR-20261112193306).
type CommitChangeWork struct {
	Policy   workpolicy.Policy
	Revision int64
	// Key is the canonical work key (workpolicy.CanonicalScalar).
	Key string
}

// enqueueCommitChange admits inv, under work's lane when it has one. The
// caller holds the app's admission lock.
func enqueueCommitChange(ctx context.Context, tx pgx.Tx, inv Invocation, work *CommitChangeWork) error {
	if work == nil {
		if err := checkInvocationAdmissionDepthDB(ctx, tx, inv); err != nil {
			return err
		}
		_, err := enqueueInvocationRow(ctx, tx, inv)
		return err
	}
	inv.WorkPolicyRevision = work.Revision
	keyed, err := prepareKeyedInvocation(inv, work.Policy, work.Key, nil)
	if err != nil {
		return err
	}
	_, _, err = enqueueKeyedInvocationTx(ctx, tx, keyed, work.Policy)
	return err
}
