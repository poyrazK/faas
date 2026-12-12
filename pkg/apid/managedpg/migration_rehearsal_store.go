package managedpg

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgresrehearsal"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

var ErrMigrationRehearsalConflict = errors.New("migration rehearsal request conflicts with an existing run")

type MigrationRehearsalStore struct {
	pool *pgxpool.Pool
	q    *sqlc.Queries
}

func NewMigrationRehearsalStore(pool *pgxpool.Pool) *MigrationRehearsalStore {
	return &MigrationRehearsalStore{pool: pool, q: sqlc.New()}
}

type rehearsalRun struct {
	api.PostgresMigrationRehearsal
	account, digest string
	plan            rehearsalPlan
	lockProbe       api.PostgresMigrationLockProbe
	traffic         map[int]api.PostgresMigrationTraffic
	workloadTraffic []storedMigrationTrafficWorkload
	writers         *api.PostgresMigrationWriterCompatibility
}

type HostedMigrationOptions struct {
	LockProbe        *MigrationLockProbePlan                   `json:"hosted_lock_probe,omitempty"`
	Traffic          *postgresrehearsal.TrafficPlan            `json:"hosted_migration_traffic,omitempty"`
	TrafficWorkloads []postgresrehearsal.NamedTrafficPlan      `json:"hosted_migration_traffic_workloads,omitempty"`
	WriterSetup      *api.PostgresMigrationWriterCompatibility `json:"hosted_writer_setup,omitempty"`
	WriterWork       *postgresrehearsal.HostedWriterWork       `json:"hosted_writer_work,omitempty"`
}

// Keep the established on-disk request fields at the top level so workers
// can consume plans created on either side of a rolling deploy.
type rehearsalPlan struct {
	api.PostgresMigrationRehearsalRequest
	HostedMigrationOptions
}

func rehearsalUUID(value string) pgtype.UUID {
	id, err := uuid.Parse(value)
	return pgtype.UUID{Bytes: id, Valid: err == nil}
}

func rehearsalView(row sqlc.ManagedPostgresMigrationRehearsal) (rehearsalRun, error) {
	r := rehearsalRun{account: uuid.UUID(row.AccountID.Bytes).String(), digest: row.RequestSha256, PostgresMigrationRehearsal: api.PostgresMigrationRehearsal{
		AppID: uuid.UUID(row.AppID.Bytes).String(), RunID: uuid.UUID(row.RunID.Bytes).String(),
		DatabaseID: uuid.UUID(row.DatabaseID.Bytes).String(), SourceDatabaseID: uuid.UUID(row.SourceDatabaseID.Bytes).String(),
		BaseSHA: row.BaseSha, HeadSHA: row.HeadSha, Status: row.Status, Step: row.Step, Code: row.Code, SQLState: row.Sqlstate,
		CreatedAt: row.CreatedAt.Time, ExpiresAt: row.ExpiresAt.Time, TestedPostgresMajor: row.TestedPostgresMajor,
	}}
	if row.CleanedAt.Valid {
		r.CleanedAt = &row.CleanedAt.Time
	}
	if row.BaseSmoke != nil {
		if err := json.Unmarshal(row.BaseSmoke, &r.BaseSmoke); err != nil {
			return rehearsalRun{}, err
		}
	}
	if row.HeadSmoke != nil {
		if err := json.Unmarshal(row.HeadSmoke, &r.HeadSmoke); err != nil {
			return rehearsalRun{}, err
		}
	}
	return r, nil
}

func (s *MigrationRehearsalStore) Start(ctx context.Context, account, app string, request api.PostgresMigrationRehearsalRequest, admit func() error) (api.PostgresMigrationRehearsal, error) {
	return s.StartHosted(ctx, account, app, request, HostedMigrationOptions{}, admit)
}

func (s *MigrationRehearsalStore) StartHosted(ctx context.Context, account, app string, request api.PostgresMigrationRehearsalRequest, options HostedMigrationOptions, admit func() error) (api.PostgresMigrationRehearsal, error) {
	if err := ValidateMigrationRehearsal(request); err != nil {
		return api.PostgresMigrationRehearsal{}, err
	}
	plan, err := json.Marshal(rehearsalPlan{PostgresMigrationRehearsalRequest: request, HostedMigrationOptions: options})
	if err != nil {
		return api.PostgresMigrationRehearsal{}, err
	}
	hash := sha256.Sum256(plan)
	digest := hex.EncodeToString(hash[:])
	if replay, err := s.requestResult(ctx, account, app, request.AttemptID, digest); !errors.Is(err, pgx.ErrNoRows) {
		return replay, err
	}
	if err := admit(); err != nil {
		return api.PostgresMigrationRehearsal{}, err
	}
	databaseID := uuid.NewSHA1(uuid.NameSpaceOID, []byte("postgres-migration-rehearsal:"+account+":"+app+":"+request.AttemptID)).String()
	now := time.Now().UTC()
	err = s.q.InsertPostgresMigrationRehearsal(ctx, s.pool, sqlc.InsertPostgresMigrationRehearsalParams{
		AccountID: rehearsalUUID(account), AppID: rehearsalUUID(app), RunID: rehearsalUUID(request.AttemptID),
		DatabaseID: rehearsalUUID(databaseID), SourceDatabaseID: rehearsalUUID(request.SourceDatabaseID),
		BaseSha: request.BaseSHA, HeadSha: request.HeadSHA, RequestSha256: digest, Plan: plan,
		CreatedAt: pgtype.Timestamptz{Time: now, Valid: true}, ExpiresAt: pgtype.Timestamptz{Time: now.Add(api.PostgresMigrationRehearsalQueueTTL), Valid: true},
	})
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return api.PostgresMigrationRehearsal{}, ErrMigrationRehearsalConflict
	}
	if err != nil {
		return api.PostgresMigrationRehearsal{}, err
	}
	return s.requestResult(ctx, account, app, request.AttemptID, digest)
}

func (s *MigrationRehearsalStore) requestResult(ctx context.Context, account, app, id, digest string) (api.PostgresMigrationRehearsal, error) {
	run, err := s.get(ctx, account, app, id)
	if err == nil && run.digest != digest {
		return api.PostgresMigrationRehearsal{}, ErrMigrationRehearsalConflict
	}
	return run.PostgresMigrationRehearsal, err
}

func (s *MigrationRehearsalStore) Get(ctx context.Context, account, app, id string) (api.PostgresMigrationRehearsal, error) {
	r, err := s.get(ctx, account, app, id)
	return r.PostgresMigrationRehearsal, err
}

func (s *MigrationRehearsalStore) get(ctx context.Context, account, app, id string) (rehearsalRun, error) {
	row, err := s.q.GetPostgresMigrationRehearsal(ctx, s.pool, sqlc.GetPostgresMigrationRehearsalParams{
		AccountID: rehearsalUUID(account), AppID: rehearsalUUID(app), RunID: rehearsalUUID(id),
	})
	if err != nil {
		return rehearsalRun{}, err
	}
	return rehearsalView(row)
}

func (s *MigrationRehearsalStore) claim(ctx context.Context) (rehearsalRun, error) {
	// Consume the work once. An interrupted SQL session cannot be replayed
	// into the same target, so expiry cleans it and the next attempt starts fresh.
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return rehearsalRun{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	row, err := s.q.LockQueuedPostgresMigrationRehearsal(ctx, tx)
	if err != nil {
		return rehearsalRun{}, err
	}
	r, err := rehearsalView(row)
	if err != nil {
		return rehearsalRun{}, err
	}
	if err := json.Unmarshal(row.Plan, &r.plan); err != nil {
		return rehearsalRun{}, err
	}
	expires, err := s.q.StartPostgresMigrationRehearsal(ctx, tx, sqlc.StartPostgresMigrationRehearsalParams{
		AppID: row.AppID, RunID: row.RunID, ExecutionSeconds: int32(api.PostgresMigrationRehearsalExecutionTTL / time.Second),
	})
	if err != nil {
		return rehearsalRun{}, err
	}
	r.Status, r.Step, r.ExpiresAt = "running", "provisioning", expires.Time
	return r, tx.Commit(ctx)
}

func (s *MigrationRehearsalStore) save(ctx context.Context, r rehearsalRun) error {
	base, err := json.Marshal(r.BaseSmoke)
	if err != nil {
		return err
	}
	head, err := json.Marshal(r.HeadSmoke)
	if err != nil {
		return err
	}
	rows, err := s.q.SavePostgresMigrationRehearsal(ctx, s.pool, sqlc.SavePostgresMigrationRehearsalParams{
		AppID: rehearsalUUID(r.AppID), RunID: rehearsalUUID(r.RunID), Status: r.Status, Step: r.Step,
		Code: r.Code, Sqlstate: r.SQLState, BaseSmoke: base, HeadSmoke: head, TestedPostgresMajor: r.TestedPostgresMajor,
	})
	if err == nil && rows != 1 {
		return ErrMigrationRehearsalConflict
	}
	return err
}

func (s *MigrationRehearsalStore) claimCleanup(ctx context.Context) (rehearsalRun, error) {
	// A timed claim keeps two sweepers from issuing concurrent provider work.
	// An interrupted sweeper leaves the row eligible again after one minute.
	row, err := s.q.ClaimPostgresMigrationRehearsalCleanup(ctx, s.pool)
	if err != nil {
		return rehearsalRun{}, err
	}
	return rehearsalView(row)
}

func (s *MigrationRehearsalStore) markCleaned(ctx context.Context, r rehearsalRun) error {
	return s.q.MarkPostgresMigrationRehearsalCleaned(ctx, s.pool, sqlc.MarkPostgresMigrationRehearsalCleanedParams{
		AppID: rehearsalUUID(r.AppID), RunID: rehearsalUUID(r.RunID),
	})
}

func (s *MigrationRehearsalStore) prune(ctx context.Context) error {
	return s.q.PrunePostgresMigrationRehearsals(ctx, s.pool)
}
