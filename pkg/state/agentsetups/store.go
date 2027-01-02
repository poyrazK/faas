// Package agentsetups stores the saved setups of hosted agents
// (ADR-20261231150500 §4-§6): what an agent's `setup` command made, as an
// image that runs mount. agentd asks for the setup of a run and builderd
// builds it. A setup's key names all that decides its content, its scope
// included, so two runs with the same key share one build.
package agentsetups

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agentsetups/sqlc"
)

// A setup's states.
const (
	Building = "building"
	Ready    = "ready"
	Failed   = "failed"
	// deleted: no run may use it any more, and its image is being deleted.
	deleted = "deleted"
)

// ScopeTrusted is the scope of a setup built from a commit on the
// repository's default branch. Every run of the repository may use it, and a
// setup of another scope is for the runs of that scope only.
const ScopeTrusted = "trusted"

// ScopeDev starts the scope of the setups of an `agent dev` agent, which holds
// only its developer's own files.
const ScopeDev = "dev:"

// Codes of a failed setup.
const (
	// CodeCommand: the command ended with an error.
	CodeCommand = "setup_failed"
	// CodeLockfileMissing: the commit has none of the lockfiles.
	CodeLockfileMissing = "setup_lockfile_missing"
	CodeTooLarge        = "setup_too_large"
	CodeSecret          = "setup_secret_found"
	// CodeInterrupted: Gregale could not build it. It is not kept: the next
	// run asks again.
	CodeInterrupted = "setup_interrupted"
)

// faults are the codes that are Gregale's own.
var faults = []string{CodeInterrupted}

// Fault reports whether a failed setup is Gregale's fault.
func Fault(code string) bool { return code == CodeInterrupted }

var (
	// ErrLeaseLost means the run or the build is no longer this caller's.
	ErrLeaseLost = errors.New("agentsetups: lease lost")
	// ErrGone means the run's setup was deleted.
	ErrGone = errors.New("agentsetups: the run's setup is not stored any more")
	// ErrNone means the run has no setup yet.
	ErrNone = errors.New("agentsetups: the run has no setup")
)

// Store is the Postgres store.
type Store struct {
	pool *pgxpool.Pool
	q    *sqlc.Queries
}

// New returns a store over pool.
func New(pool *pgxpool.Pool) *Store { return &Store{pool: pool, q: sqlc.New()} }

// Spec is what builderd needs to build a setup. The input is the commit's
// archive as the run's input drive has it.
type Spec struct {
	Repository  string   `json:"repository,omitempty"`
	Commit      string   `json:"commit,omitempty"`
	Command     string   `json:"command"`
	Lockfiles   []string `json:"lockfiles,omitempty"`
	BaseImage   string   `json:"base_image"`
	InputKey    string   `json:"input_key"`
	InputSHA256 string   `json:"input_sha256"`
	InputBytes  int64    `json:"input_bytes"`
}

// Ask names the setup a run needs.
type Ask struct {
	Key   string
	Scope string
	Spec  Spec
	// TrustedKey is the same setup's key in ScopeTrusted, for a run that may
	// use one the default branch built but must never have one built there.
	TrustedKey string
}

// ImageKey is where the image of a setup is stored. Each build has its own,
// so deleting an old one cannot delete what a later build made.
func ImageKey(accountID, setupID string) string {
	sum := sha256.Sum256([]byte("agent-setup/" + setupID))
	return agentrunproto.SetupImageKey(accountID, hex.EncodeToString(sum[:]))
}

// Setup is a run's setup.
type Setup struct {
	ID         string
	Key        string
	Scope      string
	State      string
	StorageKey string
	Bytes      int64
	// ErrorCode, ExitCode and LogTail say why a setup failed. ExitCode is set
	// when its command ended.
	ErrorCode string
	ExitCode  *int
	LogTail   string
}

// Run is a starting run and the lease its caller holds.
type Run struct{ AccountID, ID, LeaseToken string }

// ForRun returns the setup the run has already, or ErrNone. A run that waited
// gets the end of its wait, also when the failure is older than the time one
// is kept: otherwise it would wait for ever.
func (s *Store) ForRun(ctx context.Context, run Run) (Setup, error) {
	return s.start(ctx, run, func(tx pgx.Tx) (Setup, error) { return Setup{}, ErrNone })
}

// Inherit gives the run the setup of the run it continues, or ErrNone when
// that one had none.
func (s *Store) Inherit(ctx context.Context, run Run, fromRunID string) (Setup, error) {
	return s.start(ctx, run, func(tx pgx.Tx) (Setup, error) {
		n, err := s.q.InheritRunSetup(ctx, tx, sqlc.InheritRunSetupParams{RunID: run.ID, AccountID: run.AccountID, FromRunID: fromRunID})
		if err != nil {
			return Setup{}, fmt.Errorf("inherit a setup: %w", err)
		}
		if n == 0 {
			return Setup{}, ErrNone
		}
		return s.linked(ctx, tx, run)
	})
}

// Ask gives the run the setup a names, and has it built when there is none.
func (s *Store) Ask(ctx context.Context, run Run, a Ask) (Setup, error) {
	return s.start(ctx, run, func(tx pgx.Tx) (Setup, error) {
		spec, err := json.Marshal(a.Spec)
		if err != nil {
			return Setup{}, err
		}
		id, err := s.take(ctx, tx, run, a, spec)
		if err != nil {
			return Setup{}, fmt.Errorf("ask for a setup: %w", err)
		}
		row, err := s.q.LockSetup(ctx, tx, id)
		if err != nil {
			return Setup{}, fmt.Errorf("read the setup: %w", err)
		}
		waits := row.State == Building
		if err := s.q.LinkRunSetup(ctx, tx, sqlc.LinkRunSetupParams{RunID: run.ID, AccountID: run.AccountID, SetupID: id, Waited: waits}); err != nil {
			return Setup{}, fmt.Errorf("link the setup: %w", err)
		}
		if row.Scope != ScopeTrusted && !strings.HasPrefix(row.Scope, ScopeDev) {
			if err := s.q.TaintRun(ctx, tx, run.ID); err != nil {
				return Setup{}, fmt.Errorf("mark the run's input: %w", err)
			}
		}
		if waits {
			if err := s.event(ctx, tx, run, "setup_started", map[string]any{"scope": scopeLabel(row.Scope)}); err != nil {
				return Setup{}, err
			}
		}
		return s.linked(ctx, tx, run)
	})
}

// take returns the setup a run gets. A trusted one that a run may only use is
// taken here, in the run's transaction, and only when it is built: asking for
// it under its key could build it from the run's own commit.
func (s *Store) take(ctx context.Context, tx pgx.Tx, run Run, a Ask, spec []byte) (pgtype.UUID, error) {
	if a.TrustedKey != "" {
		id, err := s.q.TakeReadySetup(ctx, tx, sqlc.TakeReadySetupParams{AccountID: run.AccountID, Key: a.TrustedKey})
		if !errors.Is(err, pgx.ErrNoRows) {
			return id, err
		}
	}
	if err := s.q.RetireFailedSetup(ctx, tx, sqlc.RetireFailedSetupParams{AccountID: run.AccountID, Key: a.Key,
		Faults: faults, KeepFailedSeconds: api.AgentSetupFailureKeptSec}); err != nil {
		return pgtype.UUID{}, err
	}
	return s.q.AskSetup(ctx, tx, sqlc.AskSetupParams{AccountID: run.AccountID, Key: a.Key, Scope: a.Scope, Spec: spec})
}

// start locks the starting run and returns the setup it has. Without one,
// take gives it one.
func (s *Store) start(ctx context.Context, run Run, take func(pgx.Tx) (Setup, error)) (out Setup, err error) {
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := s.q.LockStartingRun(ctx, tx, sqlc.LockStartingRunParams{RunID: run.ID, AccountID: run.AccountID, LeaseToken: run.LeaseToken}); errors.Is(err, pgx.ErrNoRows) {
			return ErrLeaseLost
		} else if err != nil {
			return fmt.Errorf("lock the run: %w", err)
		}
		if out, err = s.linked(ctx, tx, run); errors.Is(err, ErrNone) {
			out, err = take(tx)
		}
		return err
	})
	return out, err
}

// linked returns the setup the run has, and tells its timeline once that the
// wait is over.
func (s *Store) linked(ctx context.Context, tx pgx.Tx, run Run) (Setup, error) {
	link, err := s.q.RunSetup(ctx, tx, run.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Setup{}, ErrNone
	}
	if err != nil {
		return Setup{}, fmt.Errorf("read the run's setup: %w", err)
	}
	if !link.SetupID.Valid {
		return Setup{}, ErrGone
	}
	row, err := s.q.LockSetup(ctx, tx, link.SetupID)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && row.State == deleted {
		return Setup{}, ErrGone
	}
	if err != nil {
		return Setup{}, fmt.Errorf("read the setup: %w", err)
	}
	if row.State == Ready {
		if err := s.q.TouchSetup(ctx, tx, link.SetupID); err != nil {
			return Setup{}, fmt.Errorf("touch the setup: %w", err)
		}
	}
	out := Setup{ID: row.ID, Key: row.Key, Scope: row.Scope, State: row.State, StorageKey: row.StorageKey, Bytes: row.Bytes,
		ErrorCode: row.ErrorCode, LogTail: row.LogTail}
	if row.ExitCode.Valid {
		code := int(row.ExitCode.Int32)
		out.ExitCode = &code
	}
	if row.State == Building || !link.Waited || link.ToldEnd {
		return out, nil
	}
	data := map[string]any{"state": row.State, "duration_ms": row.FinishedAt.Time.Sub(link.LinkedAt.Time).Milliseconds()}
	if row.State == Failed {
		data["outcome_code"] = row.ErrorCode
	} else if changed := json.RawMessage(row.ChangedFiles); len(changed) > len("[]") {
		data["files_not_kept"] = changed
	}
	if err := s.event(ctx, tx, run, "setup_finished", data); err != nil {
		return Setup{}, err
	}
	return out, s.q.ToldSetupEnd(ctx, tx, run.ID)
}

func (s *Store) event(ctx context.Context, tx pgx.Tx, run Run, kind string, data map[string]any) error {
	body, err := json.Marshal(data)
	if err != nil {
		return err
	}
	if err := s.q.AppendRunEvent(ctx, tx, sqlc.AppendRunEventParams{RunID: run.ID, AccountID: run.AccountID, Type: kind, Data: body}); err != nil {
		return fmt.Errorf("record %s: %w", kind, err)
	}
	return nil
}

func scopeLabel(scope string) string {
	if scope == ScopeTrusted {
		return ScopeTrusted
	}
	return "own"
}

// Claim is a setup builderd holds the build lease of.
type Claim struct {
	ID, AccountID, Key string
	Plan               api.Plan
	Spec               Spec
}

// ClaimBuild leases the oldest setup that waits for a build to owner.
func (s *Store) ClaimBuild(ctx context.Context, owner string) (Claim, bool, error) {
	p := sqlc.ClaimSetupBuildParams{Owner: owner, LeaseSeconds: api.AgentSetupLeaseSec, MaxAttempts: api.AgentSetupBuildAttempts}
	p.Plans, p.BuildsMax = byPlan(api.AgentSetupBuildsMax)
	row, err := s.q.ClaimSetupBuild(ctx, s.pool, p)
	if errors.Is(err, pgx.ErrNoRows) {
		return Claim{}, false, nil
	}
	if err != nil {
		return Claim{}, false, fmt.Errorf("claim a setup build: %w", err)
	}
	out := Claim{ID: row.ID, AccountID: row.AccountID, Key: row.Key, Plan: api.Plan(row.Plan)}
	if err := json.Unmarshal(row.Spec, &out.Spec); err != nil {
		return Claim{}, false, fmt.Errorf("setup %s: %w", row.ID, err)
	}
	return out, true, nil
}

// ExtendBuild renews the build lease.
func (s *Store) ExtendBuild(ctx context.Context, c Claim, owner string) error {
	n, err := s.q.ExtendSetupBuild(ctx, s.pool, sqlc.ExtendSetupBuildParams{ID: c.ID, Owner: owner, LeaseSeconds: api.AgentSetupLeaseSec})
	return fenced(n, err, "extend a setup build")
}

// Built is a finished build: its image, and the files of the repository that
// the command changed, which are not in it.
type Built struct {
	StorageKey   string
	Bytes        int64
	ChangedFiles []string
}

// FinishBuild makes the setup ready and wakes the runs that wait for it.
func (s *Store) FinishBuild(ctx context.Context, c Claim, owner string, b Built) error {
	changed := b.ChangedFiles[:min(len(b.ChangedFiles), api.AgentSetupChangedFilesMax)]
	body, err := json.Marshal(append([]string{}, changed...))
	if err != nil {
		return err
	}
	return s.end(ctx, "finish a setup build", func(tx pgx.Tx) (int64, error) {
		return s.q.FinishSetupBuild(ctx, tx, sqlc.FinishSetupBuildParams{ID: c.ID, Owner: owner, StorageKey: b.StorageKey, Bytes: b.Bytes, ChangedFiles: body})
	})
}

// Failure is why a build failed.
type Failure struct {
	Code     string
	ExitCode *int
	LogTail  string
}

// FailBuild fails the setup and wakes the runs that wait for it.
func (s *Store) FailBuild(ctx context.Context, c Claim, owner string, f Failure) error {
	p := sqlc.FailSetupBuildParams{ID: c.ID, Owner: owner, ErrorCode: f.Code, LogTail: tail(f.LogTail, api.AgentSetupLogTailMaxBytes)}
	if f.ExitCode != nil {
		p.ExitCode = pgtype.Int4{Int32: int32(*f.ExitCode), Valid: true}
	}
	return s.end(ctx, "fail a setup build", func(tx pgx.Tx) (int64, error) { return s.q.FailSetupBuild(ctx, tx, p) })
}

func (s *Store) end(ctx context.Context, op string, do func(pgx.Tx) (int64, error)) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		n, err := do(tx)
		if err := fenced(n, err, op); err != nil {
			return err
		}
		return s.q.NotifyRunQueued(ctx, tx)
	})
}

// Sweep fails the builds that Gregale gave up, and deletes up to limit setups
// past their account's number that nothing needs. A setup is taken from its
// runs first and its row goes last, so neither a run without its image nor an
// image without its row is left when this stops half way.
func (s *Store) Sweep(ctx context.Context, limit int, deleteObject func(ctx context.Context, storageKey string) error) (count int, err error) {
	n, err := s.q.FailLostSetupBuilds(ctx, s.pool, sqlc.FailLostSetupBuildsParams{ErrorCode: CodeInterrupted,
		MaxAttempts: api.AgentSetupBuildAttempts, MaxWaitSeconds: api.AgentSetupWaitMaxSec})
	if err != nil {
		return 0, fmt.Errorf("fail lost setup builds: %w", err)
	}
	if n > 0 {
		if err := s.q.NotifyRunQueued(ctx, s.pool); err != nil {
			return 0, fmt.Errorf("wake waiting runs: %w", err)
		}
	}
	p := sqlc.SweepableSetupsParams{MaxRows: int32(limit)}
	p.Plans, p.SetupsMax = byPlan(api.AgentSetupsMax)
	rows, err := s.q.SweepableSetups(ctx, s.pool, p)
	if err != nil {
		return 0, fmt.Errorf("list unused setups: %w", err)
	}
	for _, row := range rows {
		gone, err := s.q.RetireSetup(ctx, s.pool, sqlc.RetireSetupParams(row))
		if errors.Is(err, pgx.ErrNoRows) {
			continue // a run took it since the listing
		}
		if err != nil {
			return count, fmt.Errorf("retire setup %s: %w", row.ID, err)
		}
		key := gone.StorageKey
		if key == "" {
			key = ImageKey(gone.AccountID, row.ID) // of a build that was lost after it stored its image
		}
		if err := deleteObject(ctx, key); err != nil {
			return count, fmt.Errorf("delete the image of setup %s: %w", row.ID, err)
		}
		if err := s.q.DeleteSetup(ctx, s.pool, row.ID); err != nil {
			return count, fmt.Errorf("delete setup %s: %w", row.ID, err)
		}
		count++
	}
	return count, nil
}

// View is what a run's owner sees of its setup.
func (s *Store) View(ctx context.Context, accountID, runID string) (*api.AgentRunSetup, error) {
	row, err := s.q.RunSetupView(ctx, s.pool, sqlc.RunSetupViewParams{RunID: runID, AccountID: accountID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the run's setup: %w", err)
	}
	if row.Gone {
		return &api.AgentRunSetup{State: api.AgentRunSetupDeleted}, nil
	}
	out := &api.AgentRunSetup{State: row.State.String, LogTail: row.LogTail.String}
	if out.State == Building {
		out.State = api.AgentRunSetupPreparing
	}
	if row.State.String == Ready && len(row.ChangedFiles) > 0 {
		if err := json.Unmarshal(row.ChangedFiles, &out.FilesNotKept); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func byPlan(limits [4]int) (plans []string, values []int32) {
	for _, plan := range api.Plans {
		plans, values = append(plans, string(plan)), append(values, int32(limits[plan.PlanIndex()]))
	}
	return plans, values
}

// tail keeps the last n bytes of a log as valid UTF-8 without NUL, which
// Postgres text cannot hold.
func tail(log string, n int) string {
	log = strings.ToValidUTF8(strings.ReplaceAll(log, "\x00", ""), "")
	if len(log) > n {
		log = log[len(log)-n:]
		for log != "" && !utf8.RuneStart(log[0]) {
			log = log[1:]
		}
	}
	return log
}

func fenced(n int64, err error, op string) error {
	if err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	if n == 0 {
		return ErrLeaseLost
	}
	return nil
}
