package agents

// ADR-20261225073835 slice 4. Files on a mission's tasks. apid stores the
// bytes between two writes here: ReserveMissionFile records the upload, so the
// sweep finds every object, and CompleteMissionFile puts the file on the task.
import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// MissionFileInput is one file to put on a task.
type MissionFileInput struct {
	Task   int
	Name   string
	Bytes  int64
	SHA256 string
}

// StoredMissionFile is a file and where its bytes are. AccountID is the
// mission's account, whose storage prefix holds them.
type StoredMissionFile struct {
	MissionFile
	ID, AccountID string
	// Ready means the bytes are stored already.
	Ready bool
}

func missionFile(r sqlc.AgentMissionFile) StoredMissionFile {
	at := r.CreatedAt
	if r.ReadyAt.Valid {
		at = r.ReadyAt // when it appeared on the task
	}
	return StoredMissionFile{ID: r.ID.String(), AccountID: r.AccountID.String(), Ready: r.ReadyAt.Valid,
		MissionFile: MissionFile{Task: int(r.Number), Name: r.Name, Bytes: r.Bytes, SHA256: r.Sha256, Author: r.Author, AuthorKind: r.AuthorKind, CreatedAt: at.Time.UTC()}}
}

// checkFileName accepts a plain file name: someone who downloads it can write
// it to a folder as it is.
func checkFileName(name string) error {
	if name == "" || len(name) > api.AgentArtifactMaxNameBytes || !utf8.ValidString(name) || strings.HasPrefix(name, ".") || strings.ContainsAny(name, `/\`) ||
		strings.ContainsFunc(name, unicode.IsControl) {
		return fmt.Errorf("%w: a file needs a plain name of at most %d bytes, without folders and not starting with a dot", ErrMissionInput, api.AgentArtifactMaxNameBytes)
	}
	return nil
}

func (s *Store) missionFiles(ctx context.Context, db sqlc.DBTX, mission pgtype.UUID, tasks []int32) ([]MissionFile, error) {
	rows, err := s.q.AgentMissionFiles(ctx, db, sqlc.AgentMissionFilesParams{MissionID: mission, AllTasks: tasks == nil, Numbers: nonNilInts(tasks)})
	if err != nil {
		return nil, fmt.Errorf("read mission files: %w", err)
	}
	out := make([]MissionFile, 0, len(rows))
	for _, r := range rows {
		out = append(out, missionFile(r).MissionFile)
	}
	return out, nil
}

// MissionFiles lists the files on every task of a mission.
func (s *Store) MissionFiles(ctx context.Context, id string, a MissionActor) ([]MissionFile, error) {
	m, _, err := s.readMission(ctx, a, id)
	if err != nil {
		return nil, err
	}
	return s.missionFiles(ctx, s.pool, m.ID, nil)
}

// MissionTaskFile finds one file of a task.
func (s *Store) MissionTaskFile(ctx context.Context, id string, a MissionActor, number int, name string) (StoredMissionFile, error) {
	m, _, err := s.readMission(ctx, a, id)
	if err != nil {
		return StoredMissionFile{}, err
	}
	rows, err := s.q.AgentMissionFiles(ctx, s.pool, sqlc.AgentMissionFilesParams{MissionID: m.ID, Numbers: []int32{int32(number)}})
	if err != nil {
		return StoredMissionFile{}, fmt.Errorf("read mission files: %w", err)
	}
	if i := slices.IndexFunc(rows, func(r sqlc.AgentMissionFile) bool { return r.Name == name }); i >= 0 {
		return missionFile(rows[i]), nil
	}
	return StoredMissionFile{}, ErrNotFound
}

// ReserveMissionFile records an upload to a task that is not settled. A file
// with the same name and contents is returned as it is, Ready.
func (s *Store) ReserveMissionFile(ctx context.Context, id string, a MissionActor, in MissionFileInput, now time.Time) (StoredMissionFile, error) {
	var out StoredMissionFile
	err := s.workOn(ctx, id, a, now, func(t *missionTx) error {
		task, err := t.task(ctx, in.Task)
		if err != nil {
			return err
		}
		out, err = t.reserveFile(ctx, task, in)
		return err
	})
	return out, err
}

// CompleteMissionFile puts a stored upload on its task, in place of a file
// with the same name, and says so in the thread.
func (s *Store) CompleteMissionFile(ctx context.Context, id string, a MissionActor, f StoredMissionFile, now time.Time) (MissionFile, error) {
	var out MissionFile
	err := s.workOn(ctx, id, a, now, func(t *missionTx) error {
		task, err := t.task(ctx, f.Task)
		if err != nil {
			return err
		}
		replaced := false
		if out, replaced, err = t.completeFile(ctx, task, f.ID); err != nil {
			return err
		}
		verb := "attached"
		if replaced {
			verb = "replaced"
		}
		_, err = t.message(ctx, task.Number, TaskComment, "", fmt.Sprintf("%s %s (%s)", verb, out.Name, api.FileSizeText(out.Bytes)), t.acc.self)
		if full := (*LimitError)(nil); errors.As(err, &full) {
			return nil // held work can still finish when the thread is full
		}
		return err
	})
	return out, err
}

// AbandonMissionFile gives up an upload whose bytes were not stored: it no
// longer counts, and the sweep removes what there is of it.
func (s *Store) AbandonMissionFile(ctx context.Context, fileID string, now time.Time) error {
	return s.q.AbandonAgentMissionFile(ctx, s.pool, sqlc.AbandonAgentMissionFileParams{ID: eventID(fileID), AsOf: eventTime(now)})
}

// fileNamed is the task's file of that name, or nil.
func (t *missionTx) fileNamed(ctx context.Context, number int32, name string) (*sqlc.AgentMissionFile, error) {
	rows, err := t.s.q.AgentMissionFiles(ctx, t.tx, sqlc.AgentMissionFilesParams{MissionID: t.m.ID, Numbers: []int32{number}})
	if err != nil {
		return nil, fmt.Errorf("read mission files: %w", err)
	}
	if i := slices.IndexFunc(rows, func(r sqlc.AgentMissionFile) bool { return r.Name == name }); i >= 0 {
		return &rows[i], nil
	}
	return nil, nil
}

// mayReplace reports whether the actor may replace or remove a task's file:
// its author, the task's holder or creator, and people.
func (t *missionTx) mayReplace(task sqlc.AgentMissionTask, f sqlc.AgentMissionFile) bool {
	by := t.acc.self.ID
	return t.a.Person || f.AuthorID == by || task.CreatedBy == by || task.State == TaskClaimed && task.ClaimedBy == by
}

// checkFileChange allows changing a file while its task is not settled, so a
// result never changes after others used it. It returns the file with that
// name, or nil.
func (t *missionTx) checkFileChange(ctx context.Context, task sqlc.AgentMissionTask, name string) (*sqlc.AgentMissionFile, error) {
	if task.FinishedAt.Valid {
		return nil, fmt.Errorf("%w: #%d is %s; reopen it to change its files", ErrTaskState, task.Number, task.State)
	}
	prior, err := t.fileNamed(ctx, task.Number, name)
	if err == nil && prior != nil && !t.mayReplace(task, *prior) {
		return nil, fmt.Errorf("%w: %s attached %s", ErrFileNotYours, prior.Author, name)
	}
	return prior, err
}

// ErrFileNotYours refuses to replace or remove someone else's file.
var ErrFileNotYours = errors.New("only a person, the file's author, and the task's holder and creator can do this")

func (t *missionTx) reserveFile(ctx context.Context, task sqlc.AgentMissionTask, in MissionFileInput) (StoredMissionFile, error) {
	if err := checkFileName(in.Name); err != nil {
		return StoredMissionFile{}, err
	}
	if in.Bytes < 1 || in.Bytes > api.AgentArtifactMaxBytes {
		return StoredMissionFile{}, fmt.Errorf("%w: a file holds 1 byte to %d MiB", ErrMissionInput, api.AgentArtifactMaxBytes>>20)
	}
	prior, err := t.checkFileChange(ctx, task, in.Name)
	if err != nil {
		return StoredMissionFile{}, err
	}
	if prior != nil && prior.Sha256 == in.SHA256 {
		return missionFile(*prior), nil
	}
	// Missions of one account upload at the same time, so the account's total
	// can pass its limit by the uploads in flight.
	used, err := t.s.q.AgentMissionFileUse(ctx, t.tx, sqlc.AgentMissionFileUseParams{MissionID: t.m.ID, Number: task.Number, AccountID: t.m.AccountID})
	if err != nil {
		return StoredMissionFile{}, fmt.Errorf("read mission file use: %w", err)
	}
	files := int(used.TaskFiles) + 1
	if prior != nil {
		files--
	}
	for _, l := range []struct {
		name     string
		max, now int64
	}{{"AgentMissionFilesPerTask", api.AgentMissionFilesPerTask, int64(files)},
		{"AgentMissionFilesMaxBytes", api.AgentMissionFilesMaxBytes, used.MissionBytes + in.Bytes},
		{"AgentMissionFilesAccountMaxBytes", api.AgentMissionFilesAccountMaxBytes, used.AccountBytes + in.Bytes}} {
		if l.now > l.max {
			return StoredMissionFile{}, &LimitError{Limit: l.name, Max: int(l.max), Observed: int(l.now)}
		}
	}
	by := t.acc.self
	r, err := t.s.q.InsertAgentMissionFile(ctx, t.tx, sqlc.InsertAgentMissionFileParams{AccountID: t.m.AccountID, MissionID: t.m.ID, Number: task.Number,
		Name: in.Name, Bytes: in.Bytes, Sha256: in.SHA256, AuthorID: by.ID, Author: by.Name, AuthorKind: by.Kind, CreatedAt: eventTime(t.now)})
	return missionFile(r), err
}

func (t *missionTx) completeFile(ctx context.Context, task sqlc.AgentMissionTask, fileID string) (out MissionFile, replaced bool, err error) {
	f, err := t.s.q.PendingAgentMissionFile(ctx, t.tx, sqlc.PendingAgentMissionFileParams{ID: eventID(fileID), MissionID: t.m.ID, Number: task.Number, AuthorID: t.acc.self.ID})
	if errors.Is(err, pgx.ErrNoRows) {
		return out, false, fmt.Errorf("%w: the upload took too long; send the file again", ErrMissionInput)
	}
	if err != nil {
		return out, false, err
	}
	prior, err := t.checkFileChange(ctx, task, f.Name)
	if err != nil {
		return out, false, err
	}
	if prior != nil {
		if err := t.s.q.RemoveAgentMissionFile(ctx, t.tx, sqlc.RemoveAgentMissionFileParams{ID: prior.ID, AsOf: eventTime(t.now)}); err != nil {
			return out, false, err
		}
	}
	r, err := t.s.q.CompleteAgentMissionFile(ctx, t.tx, sqlc.CompleteAgentMissionFileParams{ID: f.ID, AsOf: eventTime(t.now)})
	return missionFile(r).MissionFile, prior != nil, err
}

// RemoveMissionFile takes a file off a task. Someone who may cancel the
// mission can at any time, also after it ended; others while they may replace
// it.
func (s *Store) RemoveMissionFile(ctx context.Context, id string, a MissionActor, number int, name string, now time.Time) error {
	return s.lockedMission(ctx, id, a, now, func(t *missionTx) error {
		task, err := t.task(ctx, number)
		if err != nil {
			return err
		}
		f, err := t.fileNamed(ctx, task.Number, name)
		if err != nil {
			return err
		}
		if f == nil {
			return ErrNotFound
		}
		open := missionRow(t.m, now).State == MissionOpen
		if !a.Person || !t.acc.manage {
			switch {
			case !t.acc.write || t.acc.self == nil:
				return ErrMissionReadOnly
			case !open:
				return ErrMissionClosed
			}
			if _, err := t.checkFileChange(ctx, task, name); err != nil {
				return err
			}
		}
		if err := s.q.RemoveAgentMissionFile(ctx, t.tx, sqlc.RemoveAgentMissionFileParams{ID: f.ID, AsOf: eventTime(now)}); err != nil || !open {
			return err
		}
		_, err = t.message(ctx, task.Number, TaskComment, "", "removed "+name, t.acc.self)
		if full := (*LimitError)(nil); errors.As(err, &full) {
			return nil // a full thread keeps no file on the task
		}
		return err
	})
}

// checkOutputFiles requires the files the task names.
func (t *missionTx) checkOutputFiles(ctx context.Context, r sqlc.AgentMissionTask) error {
	if len(r.OutputFiles) == 0 {
		return nil
	}
	files, err := t.s.missionFiles(ctx, t.tx, t.m.ID, []int32{r.Number})
	if err != nil {
		return err
	}
	var missing []string
	for _, name := range r.OutputFiles {
		if !slices.ContainsFunc(files, func(f MissionFile) bool { return f.Name == name }) {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return &TaskResultError{Missing: missing}
	}
	return nil
}

// ReserveRunFile is ReserveMissionFile for a file a worker's run made. A run
// whose claim ended gets ErrTaskClaimLost.
func (s *Store) ReserveRunFile(ctx context.Context, r OpenTaskRun, in MissionFileInput, now time.Time) (StoredMissionFile, error) {
	var out StoredMissionFile
	err := s.runFileTx(ctx, r, now, func(t *missionTx, task sqlc.AgentMissionTask) (err error) {
		out, err = t.reserveFile(ctx, task, in)
		return err
	})
	return out, err
}

// CompleteRunFile puts a run's file on its task. The task's result message
// follows, so the thread gets none for each file.
func (s *Store) CompleteRunFile(ctx context.Context, r OpenTaskRun, fileID string, now time.Time) error {
	return s.runFileTx(ctx, r, now, func(t *missionTx, task sqlc.AgentMissionTask) error {
		_, _, err := t.completeFile(ctx, task, fileID)
		return err
	})
}

func (s *Store) runFileTx(ctx context.Context, r OpenTaskRun, now time.Time, fn func(*missionTx, sqlc.AgentMissionTask) error) error {
	ran := false
	err := s.workerTx(ctx, r.MissionID, r.WorkerID, now, func(t *missionTx) error {
		task, live, err := t.liveClaim(ctx, r.Task, r.Claim)
		if err != nil || !live {
			return err
		}
		ran = true
		return fn(t, task)
	})
	if err == nil && !ran {
		return ErrTaskClaimLost
	}
	return err
}

// SweepMissionFiles removes up to limit files no task has any more. Each
// object goes while its row is locked and in a transaction of its own, as in
// SweepDevSources.
func (s *Store) SweepMissionFiles(ctx context.Context, limit int, now time.Time, remove func(ctx context.Context, accountID, id string) error) (int, error) {
	for removed := 0; removed < limit; removed++ {
		err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			f, err := s.q.UnusedAgentMissionFile(ctx, tx, eventTime(now.Add(-api.AgentMissionFileUploadSeconds*time.Second)))
			if err != nil {
				return err
			}
			if err := s.q.DeleteAgentMissionFile(ctx, tx, f.ID); err != nil {
				return err
			}
			return remove(ctx, f.AccountID.String(), f.ID.String())
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return removed, nil
		}
		if err != nil {
			return removed, fmt.Errorf("remove a mission file: %w", err)
		}
	}
	return limit, nil
}
