package state

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// ErrPreviewTestActive means the pull request's preview is being tested.
var ErrPreviewTestActive = errors.New("state: the preview is being tested")

// PreviewTester is how the previews of a production app are tested
// (ADR-20270101160000).
type PreviewTester struct {
	AppID, AccountID     string
	IntegrationID, Model string
	Tasks                []string
	Automatic            string
	MaxSteps             int
	Logins               []api.PreviewTesterLogin
	UpdatedBy            string
	EnabledAt, UpdatedAt time.Time
}

// PreviewTest is one test. Attempts identifies the claim: saving with an
// older one is refused with ErrNotFound.
type PreviewTest struct {
	ID, AppID, AccountID    string
	PullRequest             int
	DeploymentID, CommitSHA string
	Tasks                   []string
	RequestedBy             string
	State, Detail           string
	SandboxID, RunID        string
	Report                  api.PreviewTestReport
	Attempts                int64
	CommentDue              bool
	CommentURL              string
	CreatedAt               time.Time
	StartedAt, FinishedAt   *time.Time
}

// PreviewRelease is the release a pull request's preview serves.
type PreviewRelease struct{ DeploymentID, CommitSHA string }

// PreviewTesterStore keeps the settings and the tests.
type PreviewTesterStore interface {
	// SetPreviewTester keeps EnabledAt while automatic tests stay on.
	SetPreviewTester(ctx context.Context, t PreviewTester, now time.Time) (PreviewTester, error)
	PreviewTester(ctx context.Context, appID string) (PreviewTester, error)
	DeletePreviewTester(ctx context.Context, appID string) error

	// LatestPullRequestPreview is the newest serving preview of the app in
	// the pull request.
	LatestPullRequestPreview(ctx context.Context, appID string, pullRequest int, now time.Time) (PreviewRelease, error)
	// RecordPreviewTests queues the tests that start by themselves for
	// previews deployed since both since and the tester's EnabledAt.
	RecordPreviewTests(ctx context.Context, now, since time.Time, limit int) (int, error)
	// CreatePreviewTest queues a test, or is ErrPreviewTestActive.
	CreatePreviewTest(ctx context.Context, t PreviewTest, now time.Time) (PreviewTest, error)
	// ClaimPreviewTests claims tests that wait, run or still need their
	// comment.
	ClaimPreviewTests(ctx context.Context, now, leasedUntil time.Time, limit int) ([]PreviewTest, error)
	// SavePreviewTest records a claimed test; next is when it is claimed again.
	SavePreviewTest(ctx context.Context, t PreviewTest, next time.Time) error
	// CancelPreviewTest ends a test that waits or runs, or is ErrNotFound.
	CancelPreviewTest(ctx context.Context, appID, id, detail string, now time.Time) (PreviewTest, error)
	PreviewTest(ctx context.Context, appID, id string) (PreviewTest, error)
	// PreviewTests lists the newest first, of every pull request when
	// pullRequest is 0.
	PreviewTests(ctx context.Context, appID string, pullRequest, limit int) ([]PreviewTest, error)
	// DeleteOldPreviewTests keeps the newest test of each pull request.
	DeleteOldPreviewTests(ctx context.Context, before time.Time) (int, error)
}

var (
	_ PreviewTesterStore = (*PgStore)(nil)
	_ PreviewTesterStore = (*MemStore)(nil)
)

func (s *PgStore) SetPreviewTester(ctx context.Context, t PreviewTester, now time.Time) (PreviewTester, error) {
	ids, err := previewTestUUIDs(t.AppID, t.AccountID, t.IntegrationID)
	if err != nil {
		return PreviewTester{}, err
	}
	logins, err := json.Marshal(append([]api.PreviewTesterLogin{}, t.Logins...))
	if err != nil {
		return PreviewTester{}, fmt.Errorf("state: encode preview tester logins: %w", err)
	}
	row, err := sqlc.New().SetPreviewTester(ctx, s.pool, sqlc.SetPreviewTesterParams{AppID: ids[0], AccountID: ids[1], IntegrationID: ids[2],
		Model: t.Model, Tasks: append([]string{}, t.Tasks...), Automatic: t.Automatic, MaxSteps: int32(t.MaxSteps), Logins: logins, UpdatedBy: t.UpdatedBy, Now: pgTime(now)})
	if err != nil {
		return PreviewTester{}, fmt.Errorf("state: set preview tester: %w", mapErr(err))
	}
	return previewTester(row)
}

// previewTestUUIDs parses ids; one that is no UUID names nothing.
func previewTestUUIDs(ids ...string) ([]pgtype.UUID, error) {
	out := make([]pgtype.UUID, len(ids))
	for i, id := range ids {
		parsed, err := parsePgUUID(id)
		if err != nil {
			return nil, ErrNotFound
		}
		out[i] = parsed
	}
	return out, nil
}

func previewTester(row sqlc.AppPreviewTester) (PreviewTester, error) {
	out := PreviewTester{AppID: pgUUIDString(row.AppID), AccountID: pgUUIDString(row.AccountID), IntegrationID: pgUUIDString(row.IntegrationID),
		Model: row.Model, Tasks: row.Tasks, Automatic: row.Automatic, MaxSteps: int(row.MaxSteps), UpdatedBy: row.UpdatedBy,
		EnabledAt: row.EnabledAt.Time.UTC(), UpdatedAt: row.UpdatedAt.Time.UTC()}
	if err := json.Unmarshal(row.Logins, &out.Logins); err != nil {
		return out, fmt.Errorf("state: decode preview tester logins: %w", err)
	}
	return out, nil
}

func (s *PgStore) PreviewTester(ctx context.Context, appID string) (PreviewTester, error) {
	app, err := parsePgUUID(appID)
	if err != nil {
		return PreviewTester{}, ErrNotFound
	}
	row, err := sqlc.New().GetPreviewTester(ctx, s.pool, app)
	if err != nil {
		return PreviewTester{}, mapErr(err)
	}
	return previewTester(row)
}

func (s *PgStore) DeletePreviewTester(ctx context.Context, appID string) error {
	app, err := parsePgUUID(appID)
	if err != nil {
		return ErrNotFound
	}
	return previewTestRow(sqlc.New().DeletePreviewTester(ctx, s.pool, app))
}

func previewTestRow(rows int64, err error) error {
	if err != nil {
		return mapErr(err)
	}
	if rows == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PgStore) LatestPullRequestPreview(ctx context.Context, appID string, pullRequest int, now time.Time) (PreviewRelease, error) {
	app, err := parsePgUUID(appID)
	if err != nil {
		return PreviewRelease{}, ErrNotFound
	}
	row, err := sqlc.New().LatestPullRequestPreview(ctx, s.pool, sqlc.LatestPullRequestPreviewParams{PrNumber: int32(pullRequest), AppID: app, Now: pgTime(now)})
	if err != nil {
		return PreviewRelease{}, mapErr(err)
	}
	return PreviewRelease{DeploymentID: pgUUIDString(row.ID), CommitSHA: row.CommitSha}, nil
}

func (s *PgStore) RecordPreviewTests(ctx context.Context, now, since time.Time, limit int) (int, error) {
	n, err := sqlc.New().RecordPreviewTests(ctx, s.pool, sqlc.RecordPreviewTestsParams{Now: pgTime(now), Since: pgTime(since), MaxRows: int32(limit)})
	if err != nil {
		return 0, fmt.Errorf("state: record preview tests: %w", err)
	}
	return int(n), nil
}

func previewTest(row sqlc.PreviewTest) (PreviewTest, error) {
	out := PreviewTest{ID: pgUUIDString(row.ID), AppID: pgUUIDString(row.AppID), AccountID: pgUUIDString(row.AccountID), PullRequest: int(row.PrNumber),
		CommitSHA: row.CommitSha, Tasks: row.Tasks, RequestedBy: row.RequestedBy, State: row.State, Detail: row.Detail, SandboxID: row.SandboxID,
		RunID: row.RunID, Attempts: row.Attempts, CommentDue: row.CommentDue, CommentURL: row.CommentUrl, CreatedAt: row.CreatedAt.Time.UTC(),
		StartedAt: optionalTimestamptz(row.StartedAt), FinishedAt: optionalTimestamptz(row.FinishedAt)}
	if row.DeploymentID.Valid {
		out.DeploymentID = pgUUIDString(row.DeploymentID)
	}
	if err := json.Unmarshal(row.Report, &out.Report); err != nil {
		return out, fmt.Errorf("state: decode preview test report: %w", err)
	}
	return out, nil
}

func previewTests(rows []sqlc.PreviewTest, err error) ([]PreviewTest, error) {
	if err != nil {
		return nil, fmt.Errorf("state: read preview tests: %w", err)
	}
	out := make([]PreviewTest, 0, len(rows))
	for _, row := range rows {
		t, err := previewTest(row)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, nil
}

func (s *PgStore) CreatePreviewTest(ctx context.Context, t PreviewTest, now time.Time) (PreviewTest, error) {
	ids, err := previewTestUUIDs(t.AppID, t.AccountID, t.DeploymentID)
	if err != nil {
		return PreviewTest{}, err
	}
	row, err := sqlc.New().CreatePreviewTest(ctx, s.pool, sqlc.CreatePreviewTestParams{AppID: ids[0], AccountID: ids[1], PrNumber: int32(t.PullRequest),
		DeploymentID: ids[2], CommitSha: t.CommitSHA, Tasks: append([]string{}, t.Tasks...), RequestedBy: t.RequestedBy, Now: pgTime(now)})
	if err = mapErr(err); errors.Is(err, ErrNotFound) {
		return PreviewTest{}, ErrPreviewTestActive
	}
	if err != nil {
		return PreviewTest{}, fmt.Errorf("state: create preview test: %w", err)
	}
	return previewTest(row)
}

func (s *PgStore) ClaimPreviewTests(ctx context.Context, now, leasedUntil time.Time, limit int) ([]PreviewTest, error) {
	return previewTests(sqlc.New().ClaimPreviewTests(ctx, s.pool, sqlc.ClaimPreviewTestsParams{LeasedUntil: pgTime(leasedUntil), Now: pgTime(now), MaxRows: int32(limit)}))
}

func (s *PgStore) SavePreviewTest(ctx context.Context, t PreviewTest, next time.Time) error {
	id, err := parsePgUUID(t.ID)
	if err != nil {
		return ErrNotFound
	}
	report, err := json.Marshal(t.Report)
	if err != nil {
		return fmt.Errorf("state: encode preview test report: %w", err)
	}
	arg := sqlc.SavePreviewTestParams{State: t.State, Detail: t.Detail, CommitSha: t.CommitSHA, SandboxID: t.SandboxID, RunID: t.RunID, Report: report,
		CommentDue: t.CommentDue, CommentUrl: t.CommentURL, StartedAt: pgOptionalTimestamptz(t.StartedAt), FinishedAt: pgOptionalTimestamptz(t.FinishedAt),
		NextAttemptAt: pgTime(next), ID: id, Attempts: t.Attempts}
	if t.DeploymentID != "" {
		if arg.DeploymentID, err = parsePgUUID(t.DeploymentID); err != nil {
			return ErrNotFound
		}
	}
	return previewTestRow(sqlc.New().SavePreviewTest(ctx, s.pool, arg))
}

func (s *PgStore) CancelPreviewTest(ctx context.Context, appID, id, detail string, now time.Time) (PreviewTest, error) {
	ids, err := previewTestUUIDs(appID, id)
	if err != nil {
		return PreviewTest{}, err
	}
	row, err := sqlc.New().CancelPreviewTest(ctx, s.pool, sqlc.CancelPreviewTestParams{Detail: detail, Now: pgTime(now), ID: ids[1], AppID: ids[0]})
	if err != nil {
		return PreviewTest{}, mapErr(err)
	}
	return previewTest(row)
}

func (s *PgStore) PreviewTest(ctx context.Context, appID, id string) (PreviewTest, error) {
	ids, err := previewTestUUIDs(appID, id)
	if err != nil {
		return PreviewTest{}, err
	}
	row, err := sqlc.New().GetPreviewTest(ctx, s.pool, sqlc.GetPreviewTestParams{ID: ids[1], AppID: ids[0]})
	if err != nil {
		return PreviewTest{}, mapErr(err)
	}
	return previewTest(row)
}

func (s *PgStore) PreviewTests(ctx context.Context, appID string, pullRequest, limit int) ([]PreviewTest, error) {
	app, err := parsePgUUID(appID)
	if err != nil {
		return nil, ErrNotFound
	}
	return previewTests(sqlc.New().ListPreviewTests(ctx, s.pool, sqlc.ListPreviewTestsParams{AppID: app, PrNumber: int32(pullRequest), MaxRows: int32(limit)}))
}

func (s *PgStore) DeleteOldPreviewTests(ctx context.Context, before time.Time) (int, error) {
	n, err := sqlc.New().DeleteOldPreviewTests(ctx, s.pool, pgTime(before))
	if err != nil {
		return 0, fmt.Errorf("state: delete old preview tests: %w", err)
	}
	return int(n), nil
}

type memPreviewTest struct {
	PreviewTest
	nextAttemptAt time.Time
}

func (t *memPreviewTest) active() bool { return !api.PreviewTestEnded(t.State) }

func (m *MemStore) SetPreviewTester(_ context.Context, t PreviewTester, now time.Time) (PreviewTester, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.apps[t.AppID]; !ok {
		return PreviewTester{}, ErrNotFound
	}
	t.EnabledAt, t.UpdatedAt = now.UTC(), now.UTC()
	if old, ok := m.previewTesters[t.AppID]; ok && old.Automatic != api.PreviewTesterOff {
		t.EnabledAt = old.EnabledAt
	}
	if m.previewTesters == nil {
		m.previewTesters = map[string]PreviewTester{}
	}
	m.previewTesters[t.AppID] = t
	return t, nil
}

func (m *MemStore) PreviewTester(_ context.Context, appID string) (PreviewTester, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.previewTesters[appID]
	if !ok {
		return PreviewTester{}, ErrNotFound
	}
	return t, nil
}

func (m *MemStore) DeletePreviewTester(_ context.Context, appID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.previewTesters[appID]; !ok {
		return ErrNotFound
	}
	delete(m.previewTesters, appID)
	return nil
}

// previewsLocked is the newest serving preview of each of the app's pull
// requests. MemStore has preview apps only, no environment branches.
func (m *MemStore) previewsLocked(appID string) map[int]Deployment {
	parent, out := m.apps[appID], map[int]Deployment{}
	for _, d := range m.deployments {
		a := m.apps[d.AppID]
		if parent.ID == "" || a.PreviewOfSlug != parent.Slug || a.AccountID != parent.AccountID || a.PreviewPrState != PreviewPrStateOpen || a.Status == AppDeleted ||
			d.Kind != DeploymentKindPreview || d.Status != DeployLive || d.DeletedAt != nil {
			continue
		}
		if best, ok := out[a.PreviewPrNumber]; !ok || d.CreatedAt.After(best.CreatedAt) {
			out[a.PreviewPrNumber] = d
		}
	}
	return out
}

func (m *MemStore) LatestPullRequestPreview(_ context.Context, appID string, pullRequest int, _ time.Time) (PreviewRelease, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.previewsLocked(appID)[pullRequest]
	if !ok {
		return PreviewRelease{}, ErrNotFound
	}
	return PreviewRelease{DeploymentID: d.ID, CommitSHA: d.CommitSHA}, nil
}

func (m *MemStore) RecordPreviewTests(_ context.Context, now, since time.Time, limit int) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	added := 0
	for appID, tester := range m.previewTesters {
		if tester.Automatic == api.PreviewTesterOff || m.apps[appID].Status == AppDeleted {
			continue
		}
		for pr, d := range m.previewsLocked(appID) {
			if added == limit || d.CreatedAt.Before(tester.EnabledAt) || d.CreatedAt.Before(since) || m.previewTestedLocked(tester, pr, d.ID) {
				continue
			}
			m.addPreviewTestLocked(PreviewTest{AppID: appID, AccountID: tester.AccountID, PullRequest: pr, DeploymentID: d.ID, CommitSHA: d.CommitSHA, Tasks: tester.Tasks}, now)
			added++
		}
	}
	return added, nil
}

func (m *MemStore) previewTestedLocked(tester PreviewTester, pullRequest int, deploymentID string) bool {
	for _, t := range m.previewTests {
		if t.AppID == tester.AppID && t.PullRequest == pullRequest &&
			(t.active() || tester.Automatic == api.PreviewTesterPullRequest || t.DeploymentID == deploymentID) {
			return true
		}
	}
	return false
}

func (m *MemStore) addPreviewTestLocked(t PreviewTest, now time.Time) PreviewTest {
	t.ID, t.State, t.CreatedAt, t.Tasks = uuid.NewString(), api.PreviewTestQueued, now.UTC(), append([]string{}, t.Tasks...)
	if m.previewTests == nil {
		m.previewTests = map[string]*memPreviewTest{}
	}
	m.previewTests[t.ID] = &memPreviewTest{PreviewTest: t, nextAttemptAt: now}
	return t
}

func (m *MemStore) CreatePreviewTest(_ context.Context, t PreviewTest, now time.Time) (PreviewTest, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, other := range m.previewTests {
		if other.AppID == t.AppID && other.PullRequest == t.PullRequest && other.active() {
			return PreviewTest{}, ErrPreviewTestActive
		}
	}
	return m.addPreviewTestLocked(t, now), nil
}

func (m *MemStore) ClaimPreviewTests(_ context.Context, now, leasedUntil time.Time, limit int) ([]PreviewTest, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	due := slices.SortedFunc(maps.Values(m.previewTests), func(a, b *memPreviewTest) int {
		return cmp.Or(a.nextAttemptAt.Compare(b.nextAttemptAt), cmp.Compare(a.ID, b.ID))
	})
	out := []PreviewTest{}
	for _, t := range due {
		if !t.active() && !t.CommentDue || t.nextAttemptAt.After(now) || len(out) == limit {
			continue
		}
		t.Attempts++
		t.nextAttemptAt = leasedUntil
		out = append(out, t.PreviewTest)
	}
	return out, nil
}

func (m *MemStore) SavePreviewTest(_ context.Context, t PreviewTest, next time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	held := m.previewTests[t.ID]
	if held == nil || held.Attempts != t.Attempts {
		return ErrNotFound
	}
	held.PreviewTest, held.nextAttemptAt = t, next
	return nil
}

func (m *MemStore) CancelPreviewTest(_ context.Context, appID, id, detail string, now time.Time) (PreviewTest, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.previewTests[id]
	if t == nil || t.AppID != appID || !t.active() {
		return PreviewTest{}, ErrNotFound
	}
	at := now.UTC()
	t.State, t.Detail, t.FinishedAt, t.CommentDue = api.PreviewTestCancelled, detail, &at, false
	t.Attempts++
	return t.PreviewTest, nil
}

func (m *MemStore) PreviewTest(_ context.Context, appID, id string) (PreviewTest, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.previewTests[id]
	if t == nil || t.AppID != appID {
		return PreviewTest{}, ErrNotFound
	}
	return t.PreviewTest, nil
}

func (m *MemStore) PreviewTests(_ context.Context, appID string, pullRequest, limit int) ([]PreviewTest, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []PreviewTest{}
	for _, t := range m.previewTests {
		if t.AppID == appID && (pullRequest == 0 || t.PullRequest == pullRequest) {
			out = append(out, t.PreviewTest)
		}
	}
	slices.SortFunc(out, func(a, b PreviewTest) int {
		return cmp.Or(b.CreatedAt.Compare(a.CreatedAt), cmp.Compare(b.ID, a.ID))
	})
	return out[:min(len(out), limit)], nil
}

func (m *MemStore) DeleteOldPreviewTests(_ context.Context, before time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	newest := map[string]time.Time{}
	key := func(t *memPreviewTest) string { return t.AppID + "/" + strconv.Itoa(t.PullRequest) }
	for _, t := range m.previewTests {
		if t.CreatedAt.After(newest[key(t)]) {
			newest[key(t)] = t.CreatedAt
		}
	}
	deleted := 0
	for id, t := range m.previewTests {
		if t.FinishedAt != nil && t.FinishedAt.Before(before) && !t.CommentDue && t.CreatedAt.Before(newest[key(t)]) {
			delete(m.previewTests, id)
			deleted++
		}
	}
	return deleted, nil
}
