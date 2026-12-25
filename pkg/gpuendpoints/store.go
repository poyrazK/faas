package gpuendpoints

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/gpuendpoints/gpudb"
)

// Store keeps endpoints and their usage in Postgres. Provider results are
// written only under a live lease.
type Store struct {
	pool    *pgxpool.Pool
	queries *gpudb.Queries
}

func NewStore(pool *pgxpool.Pool) *Store { return &Store{pool: pool, queries: gpudb.New()} }

// lease is one worker's claim on one endpoint.
type lease struct {
	id    uuid.UUID
	token uuid.UUID
}

// Reserve inserts an endpoint if the account is below limit. The account row
// lock makes the count and the insert one step across apid replicas.
func (s *Store) Reserve(ctx context.Context, endpoint Endpoint, secrets sealedSecrets, limit int, now time.Time) (Endpoint, error) {
	account, id, err := parseIDs(endpoint.AccountID, endpoint.ID)
	if err != nil {
		return Endpoint{}, err
	}
	var row gpudb.GpuEndpoint
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := s.queries.LockAccount(ctx, tx, account); err != nil {
			return err
		}
		count, err := s.queries.CountEndpoints(ctx, tx, account)
		if err != nil {
			return err
		}
		if count >= int64(limit) {
			return ErrQuotaExceeded
		}
		spec := endpoint.Spec
		row, err = s.queries.InsertEndpoint(ctx, tx, gpudb.InsertEndpointParams{
			ID: id, AccountID: account, Name: endpoint.Name, Region: spec.Region, GpuClass: string(spec.GPUClass),
			Image: spec.Image, Port: int32(spec.Port), HealthPath: spec.HealthPath, MaxWorkers: int32(spec.MaxWorkers),
			IdleTimeoutSeconds: int32(spec.IdleTimeoutSeconds), RequestTimeoutSeconds: int32(spec.RequestTimeoutSeconds),
			MonthlySpendCapMillicents: spec.MonthlySpendCapMillicents,
			SecretsSealed:             secrets.blob, SecretNames: secrets.names, ProviderRateMillicents: endpoint.ProviderRate,
			BackendID: endpoint.BackendID, BackendFingerprint: endpoint.BackendFingerprint, Now: now,
		})
		if err != nil {
			return err
		}
		return s.raiseCap(ctx, tx, id, spec.MonthlySpendCapMillicents, now)
	})
	return endpointResult(row, err, "reserve")
}

func (s *Store) Get(ctx context.Context, accountID, endpointID string) (Endpoint, error) {
	account, id, err := parseIDs(accountID, endpointID)
	if err != nil {
		return Endpoint{}, ErrNotFound
	}
	row, err := s.queries.GetEndpoint(ctx, s.pool, gpudb.GetEndpointParams{AccountID: account, ID: id})
	return endpointResult(row, err, "get")
}

func (s *Store) FindByName(ctx context.Context, accountID, name string) (Endpoint, error) {
	account, err := uuid.Parse(accountID)
	if err != nil {
		return Endpoint{}, ErrNotFound
	}
	row, err := s.queries.GetEndpointByName(ctx, s.pool, gpudb.GetEndpointByNameParams{AccountID: account, Name: name})
	return endpointResult(row, err, "find")
}

func (s *Store) List(ctx context.Context, accountID string) ([]Endpoint, error) {
	account, err := uuid.Parse(accountID)
	if err != nil {
		return nil, ErrNotFound
	}
	rows, err := s.queries.ListEndpoints(ctx, s.pool, account)
	if err != nil {
		return nil, fmt.Errorf("gpu endpoints: list: %w", err)
	}
	endpoints := make([]Endpoint, 0, len(rows))
	for _, row := range rows {
		endpoints = append(endpoints, fromRow(row))
	}
	return endpoints, nil
}

// SetDesired stores a new specification if the endpoint is still at
// expectedGeneration. Nil secrets keep the stored ones.
func (s *Store) SetDesired(ctx context.Context, accountID, endpointID string, spec Spec, secrets *sealedSecrets, expectedGeneration int64, now time.Time) (Endpoint, error) {
	account, id, err := parseIDs(accountID, endpointID)
	if err != nil {
		return Endpoint{}, ErrNotFound
	}
	replaced := sealedSecrets{names: []string{}}
	if secrets != nil {
		replaced = *secrets
	}
	var row gpudb.GpuEndpoint
	params := gpudb.SetDesiredParams{
		ReplaceSecrets: secrets != nil, SecretsSealed: replaced.blob, SecretNames: replaced.names,
		AccountID: account, ID: id, Image: spec.Image, Port: int32(spec.Port),
		HealthPath: spec.HealthPath, MaxWorkers: int32(spec.MaxWorkers), IdleTimeoutSeconds: int32(spec.IdleTimeoutSeconds),
		RequestTimeoutSeconds: int32(spec.RequestTimeoutSeconds), MonthlySpendCapMillicents: spec.MonthlySpendCapMillicents,
		ExpectedGeneration: expectedGeneration, Now: now,
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if row, err = s.queries.SetDesired(ctx, tx, params); err != nil {
			return err
		}
		return s.raiseCap(ctx, tx, id, spec.MonthlySpendCapMillicents, now)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return Endpoint{}, ErrConflict
	}
	return endpointResult(row, err, "update")
}

func (s *Store) RequestDelete(ctx context.Context, accountID, endpointID string, now time.Time) (Endpoint, error) {
	account, id, err := parseIDs(accountID, endpointID)
	if err != nil {
		return Endpoint{}, ErrNotFound
	}
	row, err := s.queries.RequestDelete(ctx, s.pool, gpudb.RequestDeleteParams{AccountID: account, ID: id, Now: now})
	return endpointResult(row, err, "delete")
}

// raiseCap records that the month may be billed up to the cap.
func (s *Store) raiseCap(ctx context.Context, tx gpudb.DBTX, id uuid.UUID, limit int64, now time.Time) error {
	err := s.queries.RaiseMonthCap(ctx, tx, gpudb.RaiseMonthCapParams{EndpointID: id, Month: monthStart(now), CapMillicents: limit})
	if err != nil {
		return fmt.Errorf("gpu endpoints: record month cap: %w", err)
	}
	return nil
}

// MonthlyCharge is what one endpoint owes for one UTC month, never above the highest
// cap it had in that month.
type MonthlyCharge struct {
	EndpointID       string
	Name             string
	Region           string
	GPUClass         GPUClass
	GPUMilliseconds  int64
	ChargeMillicents int64
}

// BillableMonth lists the charges of the UTC month that contains at.
func (s *Store) BillableMonth(ctx context.Context, accountID string, at time.Time) ([]MonthlyCharge, error) {
	account, err := uuid.Parse(accountID)
	if err != nil {
		return nil, ErrNotFound
	}
	month := monthStart(at)
	rows, err := s.queries.BillableMonth(ctx, s.pool, gpudb.BillableMonthParams{AccountID: account, Month: month, NextMonth: month.AddDate(0, 1, 0)})
	if err != nil {
		return nil, fmt.Errorf("gpu endpoints: billable month: %w", err)
	}
	charges := make([]MonthlyCharge, 0, len(rows))
	for _, row := range rows {
		charges = append(charges, MonthlyCharge{EndpointID: row.ID.String(), Name: row.Name, Region: row.Region, GPUClass: GPUClass(row.GpuClass), GPUMilliseconds: row.GpuMilliseconds, ChargeMillicents: row.ChargeMillicents})
	}
	return charges, nil
}

type standing struct {
	status    string
	leavingAt time.Time
}

func (s *Store) accountStanding(ctx context.Context, accountID string) (standing, error) {
	id, err := uuid.Parse(accountID)
	if err != nil {
		return standing{}, ErrInvalid
	}
	row, err := s.queries.AccountStanding(ctx, s.pool, id)
	if err != nil {
		return standing{}, fmt.Errorf("gpu endpoints: read account: %w", err)
	}
	return standing{status: row.Status, leavingAt: optionalTime(row.DeletionRequestedAt)}, nil
}

func (s *Store) setProviderRate(ctx context.Context, held lease, rate int64, now time.Time) error {
	rows, err := s.queries.SetProviderRate(ctx, s.pool, gpudb.SetProviderRateParams{ID: held.id, Token: held.token, ProviderRateMillicents: rate, Now: now})
	return fenced(rows, err, "record provider price")
}

// CustomerCost sums what the customer owes for hours in [from, to).
func (s *Store) CustomerCost(ctx context.Context, endpointID string, from, to time.Time) (int64, error) {
	id, err := uuid.Parse(endpointID)
	if err != nil {
		return 0, ErrNotFound
	}
	total, err := s.queries.CustomerCost(ctx, s.pool, gpudb.CustomerCostParams{EndpointID: id, FromHour: from, ToHour: to})
	if err != nil {
		return 0, fmt.Errorf("gpu endpoints: sum usage: %w", err)
	}
	return total, nil
}

func (s *Store) due(ctx context.Context, batch int, now time.Time) ([]uuid.UUID, error) {
	ids, err := s.queries.DueEndpoints(ctx, s.pool, gpudb.DueEndpointsParams{Now: now, Batch: int32(batch)})
	if err != nil {
		return nil, fmt.Errorf("gpu endpoints: find due: %w", err)
	}
	return ids, nil
}

func (s *Store) claim(ctx context.Context, id uuid.UUID, now, until time.Time) (Endpoint, lease, error) {
	held := lease{id: id, token: uuid.New()}
	row, err := s.queries.ClaimEndpoint(ctx, s.pool, gpudb.ClaimEndpointParams{ID: id, Token: held.token, Now: now, LeaseUntil: until})
	if errors.Is(err, pgx.ErrNoRows) {
		return Endpoint{}, lease{}, ErrLeaseLost
	}
	endpoint, err := endpointResult(row, err, "claim")
	return endpoint, held, err
}

func (s *Store) markProvisionStarted(ctx context.Context, held lease, now time.Time) error {
	rows, err := s.queries.MarkProvisionStarted(ctx, s.pool, gpudb.MarkProvisionStartedParams{ID: held.id, Token: held.token, Now: now})
	return fenced(rows, err, "mark provision started")
}

func (s *Store) markComputeStopped(ctx context.Context, held lease, now time.Time) error {
	rows, err := s.queries.MarkComputeStopped(ctx, s.pool, gpudb.MarkComputeStoppedParams{ID: held.id, Token: held.token, Now: now})
	return fenced(rows, err, "mark compute stopped")
}

func (s *Store) setSuspended(ctx context.Context, held lease, reason SuspendReason, now time.Time) (Endpoint, error) {
	row, err := s.queries.SetSuspended(ctx, s.pool, gpudb.SetSuspendedParams{ID: held.id, Token: held.token, Suspended: string(reason), Now: now})
	if errors.Is(err, pgx.ErrNoRows) {
		return Endpoint{}, ErrLeaseLost
	}
	return endpointResult(row, err, "suspend")
}

func (s *Store) recordUsage(ctx context.Context, held lease, record UsageRecord, monthCap int64, through, now time.Time) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		rows, err := s.queries.AdvanceUsage(ctx, tx, gpudb.AdvanceUsageParams{ID: held.id, Token: held.token, Through: through, Now: now})
		if err := fenced(rows, err, "advance usage"); err != nil {
			return err
		}
		err = s.queries.UpsertUsage(ctx, tx, gpudb.UpsertUsageParams{
			EndpointID: held.id, Hour: record.Hour, GpuMilliseconds: record.GPUMilliseconds,
			ProviderRateMillicents: record.ProviderRate, CustomerRateMillicents: record.CustomerRate,
		})
		if err != nil {
			return fmt.Errorf("gpu endpoints: record usage: %w", err)
		}
		err = s.queries.EnsureMonthCap(ctx, tx, gpudb.EnsureMonthCapParams{EndpointID: held.id, Month: monthStart(record.Hour), CapMillicents: monthCap})
		if err != nil {
			return fmt.Errorf("gpu endpoints: record month cap: %w", err)
		}
		return nil
	})
}

// passResult is what one reconcile pass writes when it releases the lease.
type passResult struct {
	desiredGeneration  int64
	observedGeneration int64
	resourceID         string
	state              State
	errorCode          string
	nextAttemptAt      time.Time
	verifiedAt         time.Time
}

func (s *Store) commit(ctx context.Context, held lease, result passResult, now time.Time) error {
	if !codePattern.MatchString(result.errorCode) && result.errorCode != "" {
		return ErrInvalid
	}
	rows, err := s.queries.Commit(ctx, s.pool, gpudb.CommitParams{
		ID: held.id, Token: held.token, Now: now, ProviderResourceID: result.resourceID, State: string(result.state),
		ObservedGeneration: result.observedGeneration, DesiredGeneration: result.desiredGeneration,
		LastErrorCode: result.errorCode, NextAttemptAt: nullableTime(result.nextAttemptAt), VerifiedAt: nullableTime(result.verifiedAt),
	})
	return fenced(rows, err, "commit")
}

func (s *Store) finishDelete(ctx context.Context, held lease, now time.Time) error {
	rows, err := s.queries.FinishDelete(ctx, s.pool, gpudb.FinishDeleteParams{ID: held.id, Token: held.token, Now: now})
	return fenced(rows, err, "finish delete")
}

func fenced(rows int64, err error, operation string) error {
	if err != nil {
		return fmt.Errorf("gpu endpoints: %s: %w", operation, err)
	}
	if rows == 0 {
		return ErrLeaseLost
	}
	return nil
}

func parseIDs(accountID, endpointID string) (account, endpoint uuid.UUID, err error) {
	if account, err = uuid.Parse(accountID); err != nil {
		return account, endpoint, ErrInvalid
	}
	if endpoint, err = uuid.Parse(endpointID); err != nil {
		return account, endpoint, ErrInvalid
	}
	return account, endpoint, nil
}

func endpointResult(row gpudb.GpuEndpoint, err error, operation string) (Endpoint, error) {
	var pgErr *pgconn.PgError
	switch {
	case err == nil:
		return fromRow(row), nil
	case errors.Is(err, pgx.ErrNoRows):
		return Endpoint{}, ErrNotFound
	case errors.As(err, &pgErr) && pgErr.ConstraintName == "gpu_endpoints_name_idx":
		return Endpoint{}, fmt.Errorf("%w: the name is already used", ErrConflict)
	}
	return Endpoint{}, fmt.Errorf("gpu endpoints: %s: %w", operation, err)
}

func fromRow(row gpudb.GpuEndpoint) Endpoint {
	return Endpoint{
		ID: row.ID.String(), AccountID: row.AccountID.String(), Name: row.Name,
		Spec: Spec{
			Region: row.Region, GPUClass: GPUClass(row.GpuClass), Image: row.Image, Port: int(row.Port), HealthPath: row.HealthPath,
			MaxWorkers: int(row.MaxWorkers), IdleTimeoutSeconds: int(row.IdleTimeoutSeconds),
			RequestTimeoutSeconds: int(row.RequestTimeoutSeconds), MonthlySpendCapMillicents: row.MonthlySpendCapMillicents,
		},
		SecretNames: row.SecretNames, sealed: row.SecretsSealed, ProviderRate: row.ProviderRateMillicents, VerifiedAt: optionalTime(row.VerifiedAt),
		BackendID: row.BackendID, BackendFingerprint: row.BackendFingerprint, ProviderResourceID: row.ProviderResourceID, resourceIDs: row.ProviderResourceIds,
		State: State(row.State), Suspended: SuspendReason(row.Suspended), SuspendedAt: optionalTime(row.SuspendedAt),
		DesiredGeneration: row.DesiredGeneration, ObservedGeneration: row.ObservedGeneration, LastErrorCode: row.LastErrorCode,
		Attempts: int(row.Attempts), ProvisionStartedAt: optionalTime(row.ProvisionStartedAt), ComputeStoppedAt: optionalTime(row.ComputeStoppedAt),
		UsageThrough: row.UsageThrough.UTC(), NextAttemptAt: optionalTime(row.NextAttemptAt),
		CreatedAt: row.CreatedAt.UTC(), UpdatedAt: row.UpdatedAt.UTC(), DeletedAt: optionalTime(row.DeletedAt),
	}
}

func nullableTime(value time.Time) pgtype.Timestamptz {
	return pgtype.Timestamptz{Time: value, Valid: !value.IsZero()}
}

func optionalTime(value pgtype.Timestamptz) time.Time {
	if !value.Valid {
		return time.Time{}
	}
	return value.Time.UTC()
}
