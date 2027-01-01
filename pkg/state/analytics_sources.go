package state

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// Analytics event sources (ADR 20261205221000 §3).
const (
	AnalyticsSourceApp     = "app"
	AnalyticsSourceServer  = "server"
	AnalyticsSourceBrowser = "browser"
	AnalyticsSourceRequest = "request"
	// AnalyticsSourceImport marks history imported from another tool
	// (ADR-20270101182500). It feeds reports only.
	AnalyticsSourceImport = "import"
)

// Ingest key kinds (ADR 20261205221000 §1).
const (
	AnalyticsIngestKeyServer  = "server"
	AnalyticsIngestKeyBrowser = "browser"
)

// Export destination kinds (ADR 20261205221000 §5).
const (
	AnalyticsExportBucket  = "bucket"
	AnalyticsExportWebhook = "webhook"
)

var (
	// ErrAnalyticsIngestKeyLimit: the environment already holds its maximum
	// of active ingest keys.
	ErrAnalyticsIngestKeyLimit = errors.New("state: analytics ingest key limit reached")
	// ErrAnalyticsExportDestinationLimit: the environment already holds its
	// maximum of export destinations.
	ErrAnalyticsExportDestinationLimit = errors.New("state: analytics export destination limit reached")
	// ErrAnalyticsExportDestinationExists: the name is taken in the
	// environment.
	ErrAnalyticsExportDestinationExists = errors.New("state: analytics export destination exists")
)

func (in FlagEventIngest) analyticsSource() string {
	if in.Source == "" {
		return AnalyticsSourceApp
	}
	return in.Source
}

// AnalyticsIngestKey is an environment key for POST /v1/events. Only its
// hash is stored; KeyPrefix is the part shown in lists.
type AnalyticsIngestKey struct {
	ID             string     `json:"id"`
	AccountID      string     `json:"-"`
	ProjectID      string     `json:"-"`
	EnvironmentID  string     `json:"-"`
	Kind           string     `json:"kind"`
	Name           string     `json:"name"`
	KeyPrefix      string     `json:"key_prefix"`
	AllowedOrigins []string   `json:"allowed_origins"`
	CreatedBy      string     `json:"created_by,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
	LastUsedAt     *time.Time `json:"last_used_at,omitempty"`
}

// Scope is the key's environment.
func (k AnalyticsIngestKey) Scope() FeatureFlagScope {
	return FeatureFlagScope{AccountID: k.AccountID, ProjectID: k.ProjectID, EnvironmentID: k.EnvironmentID}
}

// AnalyticsIngestKeyCreate is a new key; MaxKeys bounds active keys.
type AnalyticsIngestKeyCreate struct {
	Scope          FeatureFlagScope
	Kind, Name     string
	KeyHash        []byte
	KeyPrefix      string
	AllowedOrigins []string
	CreatedBy      string
	MaxKeys        int
}

// AnalyticsSettings are an environment's analytics settings.
type AnalyticsSettings struct {
	EnvironmentID string    `json:"-"`
	RequestEvents bool      `json:"request_events"`
	UpdatedAt     time.Time `json:"updated_at,omitzero"`
}

// AnalyticsRequestFold is an environment whose request telemetry becomes
// gregale.request events, with its cursor.
type AnalyticsRequestFold struct {
	Scope           FeatureFlagScope
	EnvironmentSlug string
	CursorAt        time.Time
	CursorID        string
}

// AnalyticsTelemetryRow is one request telemetry row to fold.
type AnalyticsTelemetryRow struct {
	ID                       string
	ReceivedAt               time.Time
	CustomerID, Route        string
	Method                   string
	Status, LatencyMS, Count int
	FlagEvidence             []byte
}

// AnalyticsExportRow is one exported event.
type AnalyticsExportRow struct {
	ID   int64     `json:"id"`
	Name string    `json:"name"`
	At   time.Time `json:"at"`
	// CustomerID is empty for an anonymous visitor's event.
	CustomerID  string            `json:"customer_id,omitempty"`
	SubjectHash string            `json:"subject_hash,omitempty"`
	Value       int64             `json:"value"`
	Properties  map[string]string `json:"properties"`
	Flags       map[string]string `json:"flags"`
	Source      string            `json:"source"`
}

// AnalyticsExportQuery is one page of an environment's events after AfterID.
type AnalyticsExportQuery struct {
	EnvironmentID, Name string
	From, Until         time.Time
	AfterID             int64
	Limit               int
}

// AnalyticsExportDestination is a bucket or webhook export. SecretSealed
// is the bucket's secret key or the webhook signing secret.
type AnalyticsExportDestination struct {
	ID                 string            `json:"id"`
	AccountID          string            `json:"-"`
	ProjectID          string            `json:"-"`
	EnvironmentID      string            `json:"-"`
	Kind               string            `json:"kind"`
	Name               string            `json:"name"`
	Config             map[string]string `json:"config"`
	SecretSealed       []byte            `json:"-"`
	Enabled            bool              `json:"enabled"`
	ExportedThroughDay *time.Time        `json:"exported_through_day,omitempty"`
	CursorEventID      int64             `json:"cursor_event_id"`
	NextAttemptAt      time.Time         `json:"next_attempt_at"`
	LastSuccessAt      *time.Time        `json:"last_success_at,omitempty"`
	LastError          string            `json:"last_error,omitempty"`
	CreatedAt          time.Time         `json:"created_at"`
}

// AnalyticsExportDestinationCreate is a new destination. A webhook starts
// after the newest event; a bucket starts with ExportedThroughDay.
type AnalyticsExportDestinationCreate struct {
	Scope              FeatureFlagScope
	Kind, Name         string
	Config             map[string]string
	SecretSealed       []byte
	ExportedThroughDay *time.Time
	MaxDestinations    int
}

// AnalyticsExportSettle is the outcome of one export run.
type AnalyticsExportSettle struct {
	ID                 string
	Now, NextAttemptAt time.Time
	CursorEventID      int64
	ExportedThroughDay *time.Time
	Succeeded          bool
	LastError          string
}

// AnalyticsSourceStore keeps ingest keys, analytics settings, the request
// event fold and export destinations (ADR 20261205221000).
type AnalyticsSourceStore interface {
	CreateAnalyticsIngestKey(ctx context.Context, in AnalyticsIngestKeyCreate) (AnalyticsIngestKey, error)
	ListAnalyticsIngestKeys(ctx context.Context, environmentID string) ([]AnalyticsIngestKey, error)
	RevokeAnalyticsIngestKey(ctx context.Context, environmentID, id string, at time.Time) (bool, error)
	// AnalyticsIngestKeyByHash returns the active key with the hash, or
	// ErrNotFound.
	AnalyticsIngestKeyByHash(ctx context.Context, hash []byte) (AnalyticsIngestKey, error)
	TouchAnalyticsIngestKey(ctx context.Context, id string, at time.Time) error
	// PlatformTenantIDsByExternalRef maps the account's active tenants'
	// external references to their IDs.
	PlatformTenantIDsByExternalRef(ctx context.Context, accountID string, refs []string) (map[string]string, error)

	AnalyticsSettings(ctx context.Context, environmentID string) (AnalyticsSettings, error)
	SetAnalyticsRequestEvents(ctx context.Context, scope FeatureFlagScope, on bool, now time.Time) (AnalyticsSettings, error)
	AnalyticsRequestFolds(ctx context.Context) ([]AnalyticsRequestFold, error)
	RequestTelemetryForAnalytics(ctx context.Context, fold AnalyticsRequestFold, until time.Time, limit int) ([]AnalyticsTelemetryRow, error)
	AdvanceAnalyticsRequestCursor(ctx context.Context, environmentID string, at time.Time, id string) error

	ExportAnalyticsEvents(ctx context.Context, q AnalyticsExportQuery) ([]AnalyticsExportRow, error)
	CreateAnalyticsExportDestination(ctx context.Context, in AnalyticsExportDestinationCreate) (AnalyticsExportDestination, error)
	ListAnalyticsExportDestinations(ctx context.Context, environmentID string) ([]AnalyticsExportDestination, error)
	DeleteAnalyticsExportDestination(ctx context.Context, environmentID, name string) (bool, error)
	ClaimAnalyticsExportDestinations(ctx context.Context, now time.Time, lease time.Duration, limit int) ([]AnalyticsExportDestination, error)
	SettleAnalyticsExportDestination(ctx context.Context, in AnalyticsExportSettle) error
}

var _ AnalyticsSourceStore = (*PgStore)(nil)

func ingestKeyFromRow(id, acct, project, env pgtype.UUID, kind, name, prefix string, origins []string, by string, created, used pgtype.Timestamptz) AnalyticsIngestKey {
	if origins == nil {
		origins = []string{}
	}
	return AnalyticsIngestKey{ID: pgUUIDString(id), AccountID: pgUUIDString(acct), ProjectID: pgUUIDString(project),
		EnvironmentID: pgUUIDString(env), Kind: kind, Name: name, KeyPrefix: prefix, AllowedOrigins: origins,
		CreatedBy: by, CreatedAt: created.Time.UTC(), LastUsedAt: pgTimePtr(used)}
}

// CreateAnalyticsIngestKey implements AnalyticsSourceStore.
func (s *PgStore) CreateAnalyticsIngestKey(ctx context.Context, in AnalyticsIngestKeyCreate) (AnalyticsIngestKey, error) {
	origins := in.AllowedOrigins
	if origins == nil {
		origins = []string{}
	}
	r, err := sqlc.New().CreateAnalyticsIngestKey(ctx, s.pool, sqlc.CreateAnalyticsIngestKeyParams{
		AccountID: uuidToPgtype(in.Scope.AccountID), ProjectID: uuidToPgtype(in.Scope.ProjectID),
		EnvironmentID: uuidToPgtype(in.Scope.EnvironmentID), Kind: in.Kind, Name: in.Name, KeyHash: in.KeyHash,
		KeyPrefix: in.KeyPrefix, AllowedOrigins: origins, CreatedBy: in.CreatedBy, MaxKeys: int64(in.MaxKeys)})
	if errors.Is(err, pgx.ErrNoRows) {
		return AnalyticsIngestKey{}, ErrAnalyticsIngestKeyLimit
	}
	if err != nil {
		return AnalyticsIngestKey{}, fmt.Errorf("analytics ingest key: create: %w", err)
	}
	return ingestKeyFromRow(r.ID, r.AccountID, r.ProjectID, r.EnvironmentID, r.Kind, r.Name, r.KeyPrefix, r.AllowedOrigins, r.CreatedBy, r.CreatedAt, r.LastUsedAt), nil
}

// ListAnalyticsIngestKeys implements AnalyticsSourceStore.
func (s *PgStore) ListAnalyticsIngestKeys(ctx context.Context, environmentID string) ([]AnalyticsIngestKey, error) {
	rows, err := sqlc.New().ListAnalyticsIngestKeys(ctx, s.pool, uuidToPgtype(environmentID))
	if err != nil {
		return nil, fmt.Errorf("analytics ingest keys: list: %w", err)
	}
	out := make([]AnalyticsIngestKey, 0, len(rows))
	for _, r := range rows {
		out = append(out, ingestKeyFromRow(r.ID, r.AccountID, r.ProjectID, r.EnvironmentID, r.Kind, r.Name, r.KeyPrefix, r.AllowedOrigins, r.CreatedBy, r.CreatedAt, r.LastUsedAt))
	}
	return out, nil
}

// RevokeAnalyticsIngestKey implements AnalyticsSourceStore.
func (s *PgStore) RevokeAnalyticsIngestKey(ctx context.Context, environmentID, id string, at time.Time) (bool, error) {
	keyID := uuidToPgtype(id)
	if !keyID.Valid {
		return false, nil
	}
	n, err := sqlc.New().RevokeAnalyticsIngestKey(ctx, s.pool, sqlc.RevokeAnalyticsIngestKeyParams{
		RevokedAt: pgTimestamptzUTC(at), EnvironmentID: uuidToPgtype(environmentID), ID: keyID})
	if err != nil {
		return false, fmt.Errorf("analytics ingest key: revoke: %w", err)
	}
	return n > 0, nil
}

// AnalyticsIngestKeyByHash implements AnalyticsSourceStore.
func (s *PgStore) AnalyticsIngestKeyByHash(ctx context.Context, hash []byte) (AnalyticsIngestKey, error) {
	r, err := sqlc.New().AnalyticsIngestKeyByHash(ctx, s.pool, hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return AnalyticsIngestKey{}, ErrNotFound
	}
	if err != nil {
		return AnalyticsIngestKey{}, fmt.Errorf("analytics ingest key: lookup: %w", err)
	}
	return ingestKeyFromRow(r.ID, r.AccountID, r.ProjectID, r.EnvironmentID, r.Kind, r.Name, r.KeyPrefix, r.AllowedOrigins, r.CreatedBy, r.CreatedAt, r.LastUsedAt), nil
}

// TouchAnalyticsIngestKey implements AnalyticsSourceStore.
func (s *PgStore) TouchAnalyticsIngestKey(ctx context.Context, id string, at time.Time) error {
	if err := sqlc.New().TouchAnalyticsIngestKey(ctx, s.pool, sqlc.TouchAnalyticsIngestKeyParams{At: pgTimestamptzUTC(at), ID: uuidToPgtype(id)}); err != nil {
		return fmt.Errorf("analytics ingest key: touch: %w", err)
	}
	return nil
}

// PlatformTenantIDsByExternalRef implements AnalyticsSourceStore.
func (s *PgStore) PlatformTenantIDsByExternalRef(ctx context.Context, accountID string, refs []string) (map[string]string, error) {
	out := map[string]string{}
	if len(refs) == 0 {
		return out, nil
	}
	rows, err := sqlc.New().PlatformTenantIDsByExternalRef(ctx, s.pool, sqlc.PlatformTenantIDsByExternalRefParams{AccountID: uuidToPgtype(accountID), Refs: refs})
	if err != nil {
		return nil, fmt.Errorf("analytics: tenants by reference: %w", err)
	}
	for _, r := range rows {
		out[r.ExternalRef] = pgUUIDString(r.ID)
	}
	return out, nil
}

// AnalyticsSettings implements AnalyticsSourceStore.
func (s *PgStore) AnalyticsSettings(ctx context.Context, environmentID string) (AnalyticsSettings, error) {
	r, err := sqlc.New().AnalyticsEnvironmentSettings(ctx, s.pool, uuidToPgtype(environmentID))
	if errors.Is(err, pgx.ErrNoRows) {
		return AnalyticsSettings{EnvironmentID: environmentID}, nil
	}
	if err != nil {
		return AnalyticsSettings{}, fmt.Errorf("analytics settings: %w", err)
	}
	return AnalyticsSettings{EnvironmentID: environmentID, RequestEvents: r.RequestEvents, UpdatedAt: r.UpdatedAt.Time.UTC()}, nil
}

// SetAnalyticsRequestEvents implements AnalyticsSourceStore.
func (s *PgStore) SetAnalyticsRequestEvents(ctx context.Context, scope FeatureFlagScope, on bool, now time.Time) (AnalyticsSettings, error) {
	r, err := sqlc.New().SetAnalyticsRequestEvents(ctx, s.pool, sqlc.SetAnalyticsRequestEventsParams{
		EnvironmentID: uuidToPgtype(scope.EnvironmentID), AccountID: uuidToPgtype(scope.AccountID), RequestEvents: on, Now: pgTimestamptzUTC(now)})
	if err != nil {
		return AnalyticsSettings{}, fmt.Errorf("analytics settings: set: %w", err)
	}
	return AnalyticsSettings{EnvironmentID: scope.EnvironmentID, RequestEvents: r.RequestEvents, UpdatedAt: r.UpdatedAt.Time.UTC()}, nil
}

// AnalyticsRequestFolds implements AnalyticsSourceStore.
func (s *PgStore) AnalyticsRequestFolds(ctx context.Context) ([]AnalyticsRequestFold, error) {
	rows, err := sqlc.New().AnalyticsRequestEventEnvironments(ctx, s.pool)
	if err != nil {
		return nil, fmt.Errorf("analytics request folds: %w", err)
	}
	out := make([]AnalyticsRequestFold, 0, len(rows))
	for _, r := range rows {
		f := AnalyticsRequestFold{Scope: FeatureFlagScope{AccountID: pgUUIDString(r.AccountID), ProjectID: pgUUIDString(r.ProjectID),
			EnvironmentID: pgUUIDString(r.EnvironmentID)}, EnvironmentSlug: r.EnvironmentSlug, CursorAt: r.RequestCursorAt.Time.UTC()}
		if r.RequestCursorID.Valid {
			f.CursorID = pgUUIDString(r.RequestCursorID)
		}
		out = append(out, f)
	}
	return out, nil
}

// analyticsCursorZeroID orders before every row id at the same received_at.
const analyticsCursorZeroID = "00000000-0000-0000-0000-000000000000"

// RequestTelemetryForAnalytics implements AnalyticsSourceStore.
func (s *PgStore) RequestTelemetryForAnalytics(ctx context.Context, fold AnalyticsRequestFold, until time.Time, limit int) ([]AnalyticsTelemetryRow, error) {
	cursorID := fold.CursorID
	if cursorID == "" {
		cursorID = analyticsCursorZeroID
	}
	rows, err := sqlc.New().RequestTelemetryForAnalytics(ctx, s.pool, sqlc.RequestTelemetryForAnalyticsParams{
		AccountID: uuidToPgtype(fold.Scope.AccountID), ProjectID: uuidToPgtype(fold.Scope.ProjectID),
		EnvironmentSlug: fold.EnvironmentSlug, CursorAt: pgTimestamptzUTC(fold.CursorAt), CursorID: uuidToPgtype(cursorID),
		Until: pgTimestamptzUTC(until), RowLimit: int32(limit)})
	if err != nil {
		return nil, fmt.Errorf("analytics request telemetry: %w", err)
	}
	out := make([]AnalyticsTelemetryRow, 0, len(rows))
	for _, r := range rows {
		out = append(out, AnalyticsTelemetryRow{ID: pgUUIDString(r.ID), ReceivedAt: r.ReceivedAt.Time.UTC(), CustomerID: pgUUIDString(r.PlatformTenantID),
			Route: r.Route, Method: r.Method, Status: int(r.Status), LatencyMS: int(r.LatencyMs), Count: int(r.Count), FlagEvidence: r.FlagEvidence})
	}
	return out, nil
}

// AdvanceAnalyticsRequestCursor implements AnalyticsSourceStore.
func (s *PgStore) AdvanceAnalyticsRequestCursor(ctx context.Context, environmentID string, at time.Time, id string) error {
	if err := sqlc.New().AdvanceAnalyticsRequestCursor(ctx, s.pool, sqlc.AdvanceAnalyticsRequestCursorParams{
		CursorAt: pgTimestamptzUTC(at), CursorID: uuidToPgtype(id), EnvironmentID: uuidToPgtype(environmentID)}); err != nil {
		return fmt.Errorf("analytics request cursor: %w", err)
	}
	return nil
}

// ExportAnalyticsEvents implements AnalyticsSourceStore.
func (s *PgStore) ExportAnalyticsEvents(ctx context.Context, q AnalyticsExportQuery) ([]AnalyticsExportRow, error) {
	rows, err := sqlc.New().ExportAnalyticsEvents(ctx, s.pool, sqlc.ExportAnalyticsEventsParams{
		EnvironmentID: uuidToPgtype(q.EnvironmentID), FromAt: pgTimestamptzUTC(q.From), UntilAt: pgTimestamptzUTC(q.Until),
		Name: q.Name, AfterID: q.AfterID, RowLimit: int32(q.Limit)})
	if err != nil {
		return nil, fmt.Errorf("analytics export: %w", err)
	}
	out := make([]AnalyticsExportRow, 0, len(rows))
	for _, r := range rows {
		row := AnalyticsExportRow{ID: r.ID, Name: r.Name, At: r.At.Time.UTC(), CustomerID: pgUUIDString(r.CustomerID),
			Value: r.Value, Source: r.Source, Properties: map[string]string{}, Flags: map[string]string{}}
		if len(r.SubjectHash) > 0 {
			row.SubjectHash = hex.EncodeToString(r.SubjectHash)
		}
		if err := json.Unmarshal(r.Properties, &row.Properties); err != nil {
			return nil, fmt.Errorf("analytics export: properties: %w", err)
		}
		if err := json.Unmarshal(r.Flags, &row.Flags); err != nil {
			return nil, fmt.Errorf("analytics export: flags: %w", err)
		}
		out = append(out, row)
	}
	return out, nil
}

func pgDatePtr(t *time.Time) pgtype.Date {
	if t == nil {
		return pgtype.Date{}
	}
	return pgtype.Date{Time: t.UTC(), Valid: true}
}

func datePtr(d pgtype.Date) *time.Time {
	if !d.Valid {
		return nil
	}
	t := d.Time.UTC()
	return &t
}

type exportDestinationRow struct {
	ID, AccountID, ProjectID, EnvironmentID pgtype.UUID
	Kind, Name                              string
	Config, SecretSealed                    []byte
	Enabled                                 bool
	ExportedThroughDay                      pgtype.Date
	CursorEventID                           int64
	NextAttemptAt, LastSuccessAt            pgtype.Timestamptz
	LastError                               string
	CreatedAt                               pgtype.Timestamptz
}

func (r exportDestinationRow) destination() (AnalyticsExportDestination, error) {
	d := AnalyticsExportDestination{ID: pgUUIDString(r.ID), AccountID: pgUUIDString(r.AccountID), ProjectID: pgUUIDString(r.ProjectID),
		EnvironmentID: pgUUIDString(r.EnvironmentID), Kind: r.Kind, Name: r.Name, SecretSealed: r.SecretSealed, Enabled: r.Enabled,
		ExportedThroughDay: datePtr(r.ExportedThroughDay), CursorEventID: r.CursorEventID, NextAttemptAt: r.NextAttemptAt.Time.UTC(),
		LastSuccessAt: pgTimePtr(r.LastSuccessAt), LastError: r.LastError, CreatedAt: r.CreatedAt.Time.UTC(), Config: map[string]string{}}
	if err := json.Unmarshal(r.Config, &d.Config); err != nil {
		return d, fmt.Errorf("analytics export destination: config: %w", err)
	}
	return d, nil
}

// CreateAnalyticsExportDestination implements AnalyticsSourceStore.
func (s *PgStore) CreateAnalyticsExportDestination(ctx context.Context, in AnalyticsExportDestinationCreate) (AnalyticsExportDestination, error) {
	config, err := json.Marshal(in.Config)
	if err != nil {
		return AnalyticsExportDestination{}, fmt.Errorf("analytics export destination: config: %w", err)
	}
	r, err := sqlc.New().CreateAnalyticsExportDestination(ctx, s.pool, sqlc.CreateAnalyticsExportDestinationParams{
		AccountID: uuidToPgtype(in.Scope.AccountID), ProjectID: uuidToPgtype(in.Scope.ProjectID), EnvironmentID: uuidToPgtype(in.Scope.EnvironmentID),
		Kind: in.Kind, Name: in.Name, Config: config, SecretSealed: in.SecretSealed, ExportedThroughDay: pgDatePtr(in.ExportedThroughDay),
		MaxDestinations: int64(in.MaxDestinations)})
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return AnalyticsExportDestination{}, ErrAnalyticsExportDestinationLimit
	case isUniqueViolation(err):
		return AnalyticsExportDestination{}, ErrAnalyticsExportDestinationExists
	case err != nil:
		return AnalyticsExportDestination{}, fmt.Errorf("analytics export destination: create: %w", err)
	}
	return exportDestinationRow(r).destination()
}

// ListAnalyticsExportDestinations implements AnalyticsSourceStore.
func (s *PgStore) ListAnalyticsExportDestinations(ctx context.Context, environmentID string) ([]AnalyticsExportDestination, error) {
	rows, err := sqlc.New().ListAnalyticsExportDestinations(ctx, s.pool, uuidToPgtype(environmentID))
	if err != nil {
		return nil, fmt.Errorf("analytics export destinations: %w", err)
	}
	out := make([]AnalyticsExportDestination, 0, len(rows))
	for _, r := range rows {
		d, err := exportDestinationRow(r).destination()
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, nil
}

// DeleteAnalyticsExportDestination implements AnalyticsSourceStore.
func (s *PgStore) DeleteAnalyticsExportDestination(ctx context.Context, environmentID, name string) (bool, error) {
	n, err := sqlc.New().DeleteAnalyticsExportDestination(ctx, s.pool, sqlc.DeleteAnalyticsExportDestinationParams{EnvironmentID: uuidToPgtype(environmentID), Name: name})
	if err != nil {
		return false, fmt.Errorf("analytics export destination: delete: %w", err)
	}
	return n > 0, nil
}

// ClaimAnalyticsExportDestinations implements AnalyticsSourceStore.
func (s *PgStore) ClaimAnalyticsExportDestinations(ctx context.Context, now time.Time, lease time.Duration, limit int) ([]AnalyticsExportDestination, error) {
	rows, err := sqlc.New().ClaimAnalyticsExportDestinations(ctx, s.pool, sqlc.ClaimAnalyticsExportDestinationsParams{
		Now: pgTimestamptzUTC(now), LeaseSeconds: lease.Seconds(), RowLimit: int32(limit)})
	if err != nil {
		return nil, fmt.Errorf("analytics export destinations: claim: %w", err)
	}
	out := make([]AnalyticsExportDestination, 0, len(rows))
	for _, r := range rows {
		d, err := exportDestinationRow(r).destination()
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, nil
}

// SettleAnalyticsExportDestination implements AnalyticsSourceStore.
func (s *PgStore) SettleAnalyticsExportDestination(ctx context.Context, in AnalyticsExportSettle) error {
	if err := sqlc.New().SettleAnalyticsExportDestination(ctx, s.pool, sqlc.SettleAnalyticsExportDestinationParams{
		NextAttemptAt: pgTimestamptzUTC(in.NextAttemptAt), CursorEventID: in.CursorEventID, ExportedThroughDay: pgDatePtr(in.ExportedThroughDay),
		Succeeded: in.Succeeded, Now: pgTimestamptzUTC(in.Now), LastError: truncateExportError(in.LastError), ID: uuidToPgtype(in.ID)}); err != nil {
		return fmt.Errorf("analytics export destination: settle: %w", err)
	}
	return nil
}

func truncateExportError(s string) string {
	if len(s) <= 1024 {
		return s
	}
	return s[:1021] + "..."
}

// foldsConversions reports whether a batch also counts as experiment
// conversions: browser and imported events are analytics only, and request
// events already reach experiments as request telemetry.
func (in FlagEventIngest) foldsConversions() bool {
	return in.Source != AnalyticsSourceBrowser && in.Source != AnalyticsSourceRequest && in.Source != AnalyticsSourceImport
}

// withoutCustomer is an imported event whose customer is not one of the
// account's, kept under its subject alone; false when it has none.
func (in FlagEventIngest) withoutCustomer(e FlagConversionEvent) (FlagConversionEvent, bool) {
	e.CustomerID = ""
	return e, in.Source == AnalyticsSourceImport && e.Subject != ""
}

// keepsAnonymous reports whether an event without a customer is stored: an
// anonymous visitor's, sent with a browser key and carrying a subject
// (ADR-20261220100138 §3). It exists only as product analytics.
func (in FlagEventIngest) keepsAnonymous(e FlagConversionEvent) bool {
	return in.Anonymous && in.Analytics && in.analyticsSource() == AnalyticsSourceBrowser && e.CustomerID == "" && e.Subject != ""
}

// withinQuota returns the events the month's quota still has room for, in
// order, and how many of them are anonymous visitors'. Those take at most
// AnonymousQuota: anyone can copy a browser key from a page, and must not be
// able to use up the quota of events that name a customer.
func (in FlagEventIngest) withinQuota(events []FlagConversionEvent, accepted, acceptedAnonymous int64) ([]FlagConversionEvent, int64) {
	out := events[:0:0]
	var anonymous int64
	for _, e := range events {
		if accepted+int64(len(out)) >= in.Quota {
			break
		}
		if in.keepsAnonymous(e) {
			if acceptedAnonymous+anonymous >= in.AnonymousQuota {
				continue
			}
			anonymous++
		}
		out = append(out, e)
	}
	return out, anonymous
}
