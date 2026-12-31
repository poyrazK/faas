package agents

// ADR-20261225073835 slice 4: files on mission tasks. The bytes are in the
// agent artifact store under the account that owns the mission.
import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/agentartifacts"
	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
)

type missionFileStore interface {
	MissionTaskFile(ctx context.Context, id string, a agentstore.MissionActor, number int, name string) (agentstore.StoredMissionFile, error)
	ReserveMissionFile(ctx context.Context, id string, a agentstore.MissionActor, in agentstore.MissionFileInput, now time.Time) (agentstore.StoredMissionFile, error)
	CompleteMissionFile(ctx context.Context, id string, a agentstore.MissionActor, f agentstore.StoredMissionFile, now time.Time) (agentstore.MissionFile, error)
	AbandonMissionFile(ctx context.Context, fileID string, now time.Time) error
	RemoveMissionFile(ctx context.Context, id string, a agentstore.MissionActor, number int, name string, now time.Time) error
	ReserveRunFile(ctx context.Context, r agentstore.OpenTaskRun, in agentstore.MissionFileInput, now time.Time) (agentstore.StoredMissionFile, error)
	CompleteRunFile(ctx context.Context, r agentstore.OpenTaskRun, fileID string, now time.Time) error
	SweepMissionFiles(ctx context.Context, limit int, now time.Time, remove func(ctx context.Context, accountID, id string) error) (int, error)
}

var _ missionFileStore = (*agentstore.Store)(nil)

var errMissionFilesOff = errors.New("files are unavailable on this control-plane host")

func (h *Handler) missionFileStore() (missionFileStore, error) {
	store, ok := h.Store.(missionFileStore)
	if !ok || h.Files == nil {
		return nil, errMissionFilesOff
	}
	return store, nil
}

// PutMissionFile handles PUT
// /v1/agent-missions/{id}/tasks/{number}/files/{name}: the body is the file.
func (h *Handler) PutMissionFile(w http.ResponseWriter, r *http.Request, acct state.Account) {
	h.missionTask(w, r, acct, "agent_mission.file_attach", r.URL.Query().Get("as"), func(tasks missionTaskStore, a agentstore.MissionActor) (any, error) {
		// Refuse a stranger before reading what they send.
		if _, err := tasks.ReadableMission(r.Context(), a, r.PathValue("id")); err != nil {
			return nil, err
		}
		ctx, cancel := context.WithTimeout(r.Context(), api.AgentArtifactTransferSeconds*time.Second)
		defer cancel()
		deadline, _ := ctx.Deadline()
		controller := http.NewResponseController(w)
		_ = controller.SetReadDeadline(deadline)
		_ = controller.SetWriteDeadline(deadline.Add(5 * time.Second))
		content, err := io.ReadAll(http.MaxBytesReader(w, r.Body, api.AgentArtifactMaxBytes))
		if large := (*http.MaxBytesError)(nil); errors.As(err, &large) {
			return nil, missionInput("a file holds at most %d MiB", api.AgentArtifactMaxBytes>>20)
		}
		if err != nil {
			return nil, missionInput("the upload ended early")
		}
		return h.attachMissionFile(ctx, r.PathValue("id"), a, taskNumber(r), r.PathValue("name"), content)
	})
}

// attachMissionFile stores a file and puts it on the task.
func (h *Handler) attachMissionFile(ctx context.Context, mission string, a agentstore.MissionActor, task int, name string, content []byte) (agentstore.MissionFile, error) {
	store, err := h.missionFileStore()
	if err != nil {
		return agentstore.MissionFile{}, err
	}
	f, err := store.ReserveMissionFile(ctx, mission, a, missionFileInput(task, name, content), h.now())
	if err != nil || f.Ready {
		return f.MissionFile, err
	}
	out := agentstore.MissionFile{}
	err = h.storeMissionFile(ctx, store, f, content, func() (err error) {
		out, err = store.CompleteMissionFile(ctx, mission, a, f, h.now())
		return err
	})
	return out, err
}

func missionFileInput(task int, name string, content []byte) agentstore.MissionFileInput {
	return agentstore.MissionFileInput{Task: task, Name: name, Bytes: int64(len(content)), SHA256: agentartifacts.Digest(content)}
}

// storeMissionFile stores a reserved upload's bytes and completes it. An
// upload that fails is given up at once, so it stops counting.
func (h *Handler) storeMissionFile(ctx context.Context, store missionFileStore, f agentstore.StoredMissionFile, content []byte, complete func() error) error {
	err := h.Files.Put(ctx, agentartifacts.Key(f.AccountID, f.ID), bytes.NewReader(content))
	if err != nil {
		err = fmt.Errorf("store mission file: %w", err)
	} else {
		err = complete()
	}
	if err == nil {
		return nil
	}
	// ctx may be what ended the upload.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	return errors.Join(err, store.AbandonMissionFile(ctx, f.ID, h.now()))
}

func (h *Handler) readMissionFile(ctx context.Context, mission string, a agentstore.MissionActor, task int, name string) (agentstore.MissionFile, []byte, error) {
	store, err := h.missionFileStore()
	if err != nil {
		return agentstore.MissionFile{}, nil, err
	}
	f, err := store.MissionTaskFile(ctx, mission, a, task, name)
	if err != nil {
		return f.MissionFile, nil, err
	}
	content, err := agentartifacts.Read(ctx, h.Files, f.AccountID, f.ID, f.SHA256)
	if err != nil {
		return f.MissionFile, nil, fmt.Errorf("read mission file: %w", err)
	}
	return f.MissionFile, content, nil
}

// GetMissionFile handles GET
// /v1/agent-missions/{id}/tasks/{number}/files/{name}: the file's bytes. A
// browser saves them: someone else wrote them, so it must not show them.
func (h *Handler) GetMissionFile(w http.ResponseWriter, r *http.Request, acct state.Account) {
	a, prob := missionActor(r, acct, "")
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	h.ServeMissionFile(w, r, acct, a, r.PathValue("id"), taskNumber(r), r.PathValue("name"))
}

// ServeMissionFile writes a task's file, or the problem.
func (h *Handler) ServeMissionFile(w http.ResponseWriter, r *http.Request, acct state.Account, a agentstore.MissionActor, mission string, task int, name string) {
	f, content, err := h.readMissionFile(r.Context(), mission, a, task, name)
	if err != nil {
		api.WriteProblem(w, h.missionProblem(acct, "agent_mission.file", err))
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.Itoa(len(content)))
	w.Header().Set("Content-Disposition", contentDisposition(f.Name))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-store")
	_, _ = w.Write(content)
}

// DeleteMissionFile handles DELETE
// /v1/agent-missions/{id}/tasks/{number}/files/{name}.
func (h *Handler) DeleteMissionFile(w http.ResponseWriter, r *http.Request, acct state.Account) {
	h.missionTask(w, r, acct, "agent_mission.file_remove", r.URL.Query().Get("as"), func(_ missionTaskStore, a agentstore.MissionActor) (any, error) {
		store, err := h.missionFileStore()
		if err != nil {
			return nil, err
		}
		task, name := taskNumber(r), r.PathValue("name")
		if err := store.RemoveMissionFile(r.Context(), r.PathValue("id"), a, task, name, h.now()); err != nil {
			return nil, err
		}
		h.missionAudit(r, "agent_mission.file_removed", acct, map[string]any{"mission_id": r.PathValue("id"), "task": task, "name": name})
		return struct{}{}, nil
	})
}

// attachRunFiles puts the output files of a finished run on its task and
// returns the names it had to leave out.
func (h *Handler) attachRunFiles(ctx context.Context, r agentstore.OpenTaskRun, files []agentstore.OutputFile) ([]string, error) {
	store, err := h.missionFileStore()
	if err != nil {
		if len(files) > 0 {
			h.warn("mission run files", "err", err)
		}
		return nil, nil
	}
	var left []string
	used := map[string]bool{}
	for _, f := range files {
		// A task's files have no folders, so two names can become one.
		name := strings.ReplaceAll(f.Name, "/", "-")
		if used[name] {
			left = append(left, f.Name)
			continue
		}
		used[name] = true
		attached, err := h.attachRunFile(ctx, store, r, f, name)
		if errors.Is(err, agentstore.ErrTaskClaimLost) {
			return nil, nil // the caller sees it too
		}
		if err != nil {
			return nil, err
		}
		if !attached {
			left = append(left, name)
		}
	}
	return left, nil
}

func (h *Handler) attachRunFile(ctx context.Context, store missionFileStore, r agentstore.OpenTaskRun, f agentstore.OutputFile, name string) (bool, error) {
	if f.Key == "" || f.Size < 1 || f.Size > api.AgentArtifactMaxBytes {
		return false, nil
	}
	content, err := h.readObject(ctx, f.Key)
	if storage.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	stored, err := store.ReserveRunFile(ctx, r, missionFileInput(r.Task, name, content), h.now())
	if limit := (*agentstore.LimitError)(nil); errors.As(err, &limit) || errors.Is(err, agentstore.ErrMissionInput) {
		return false, nil
	}
	if err != nil || stored.Ready {
		return err == nil, err
	}
	err = h.storeMissionFile(ctx, store, stored, content, func() error { return store.CompleteRunFile(ctx, r, stored.ID, h.now()) })
	return err == nil, err
}

func (h *Handler) readObject(ctx context.Context, key string) ([]byte, error) {
	body, err := h.Files.Get(ctx, key)
	if err != nil {
		return nil, err
	}
	defer func() { _ = body.Close() }()
	content, err := io.ReadAll(io.LimitReader(body, api.AgentArtifactMaxBytes+1))
	if err == nil && len(content) > api.AgentArtifactMaxBytes {
		err = errors.New("the output file is larger than its record says")
	}
	return content, err
}

// taskPromptFile tells a run where one of its task's files is.
type taskPromptFile struct {
	Task  int    `json:"task"`
	Name  string `json:"name"`
	Bytes int64  `json:"bytes"`
	Path  string `json:"path,omitempty"`
}

// runInputPath is where a run finds a file of its archive.
func runInputPath(name string, checkout bool) string {
	if checkout { // the repository is there; agentd puts the files next to it
		return "/input/" + name
	}
	return "/input/" + agentrunproto.CheckoutDir + "/" + name
}

// promptFiles says where a run finds the files. A run that continues task
// goes on in the workspace of the runs that made the task's own agent files,
// so those get no path. It is 0 for a run that starts afresh.
func promptFiles(files []agentstore.MissionFile, continues int, checkout bool) []taskPromptFile {
	out := make([]taskPromptFile, 0, len(files))
	for _, f := range files {
		p := taskPromptFile{Task: f.Task, Name: f.Name, Bytes: f.Bytes}
		if !madeByRunOf(f, continues) {
			p.Path = runInputPath(runFilePath(f), checkout)
		}
		out = append(out, p)
	}
	return out
}

// madeByRunOf reports a file that a worker's run put on the task itself.
func madeByRunOf(f agentstore.MissionFile, task int) bool {
	return f.Task == task && f.AuthorKind == agentstore.ParticipantAgent
}

// errTaskFilesChanged means the files of a claim are not the ones it was
// gathered with, so what was decided about its run no longer holds.
var errTaskFilesChanged = errors.New("the task's files changed while its run was started")

// runFilesLimits bound the files a run gets, which are fewer next to a
// checkout.
func runFilesLimits(checkout bool) (count int, bytes int64) {
	if checkout {
		return api.AgentMissionCheckoutFilesMax, api.AgentMissionCheckoutFilesMaxBytes
	}
	return runFilesMax, api.AgentMissionRunFilesMaxBytes
}

// runFilesMax bounds how many files a run is told of.
const runFilesMax = 64

// taskRunFiles picks the files a run gets: its task's first, then those of
// the tasks it needed, as far as they fit.
// The file of the team's inputs, if there is one, takes its part first.
func taskRunFiles(d agentstore.MissionTaskDetail, checkout bool, teamInputs []byte) (files []agentstore.MissionFile, left []string) {
	ordered := slices.Clone(d.Files)
	slices.SortStableFunc(ordered, func(a, b agentstore.MissionFile) int {
		switch {
		case a.Task == b.Task:
			return 0
		case a.Task == d.Number:
			return -1
		case b.Task == d.Number:
			return 1
		}
		return a.Task - b.Task
	})
	count, bytes := runFilesLimits(checkout)
	if teamInputs != nil {
		count, bytes = count-1, bytes-int64(len(teamInputs))
	}
	var total int64
	for _, f := range ordered {
		if total+f.Bytes > bytes || len(files) == count {
			left = append(left, fmt.Sprintf("the file %s of #%d", f.Name, f.Task))
			continue
		}
		total += f.Bytes
		files = append(files, f)
	}
	if n := len(left); n > 10 {
		left = append(left[:10], fmt.Sprintf("%d more files", n-10))
	}
	return files, left
}

func runFilePath(f agentstore.MissionFile) string {
	return path.Join(agentrunproto.CustomerFilesDir, strconv.Itoa(f.Task), f.Name)
}

// teamInputsPath is the file of a team's inputs that are too large for a
// prompt, next to the folders of the tasks' files.
const teamInputsPath = agentrunproto.CustomerFilesDir + "/team-inputs.json"

// runFilesSource stores a task's files as the working files of its run, and
// the team's inputs when they are a file. The same files make the same
// archive, so a retry stores nothing again.
func (h *Handler) runFilesSource(ctx context.Context, acct state.Account, mission string, files []agentstore.MissionFile, teamInputs []byte) (*agentstore.RunSource, error) {
	if len(files) == 0 && teamInputs == nil {
		return nil, nil
	}
	store, ok := h.Store.(DevRunStore)
	if !ok {
		return nil, errMissionFilesOff
	}
	// A worker belongs to the account that owns the mission.
	owner := agentstore.MissionActor{AccountID: acct.ID}
	staged, err := os.CreateTemp("", "gregale-mission-files-*")
	if err != nil {
		return nil, fmt.Errorf("stage mission files: %w", err)
	}
	defer func() { _ = staged.Close(); _ = os.Remove(staged.Name()) }()
	hash := sha256.New()
	gz := gzip.NewWriter(io.MultiWriter(staged, hash))
	out := tar.NewWriter(gz)
	// The archive's first folder is dropped when the run's VM unpacks it.
	add := func(name string, content []byte) error {
		err := out.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: "mission/" + name, Mode: 0o644, Size: int64(len(content))})
		if err == nil {
			_, err = out.Write(content)
		}
		if err != nil {
			return fmt.Errorf("stage mission files: %w", err)
		}
		return nil
	}
	if teamInputs != nil {
		if err := add(teamInputsPath, teamInputs); err != nil {
			return nil, err
		}
	}
	for _, f := range files {
		now, content, err := h.readMissionFile(ctx, mission, owner, f.Task, f.Name)
		// Whether the run is trusted was decided for these contents.
		if errors.Is(err, agentstore.ErrNotFound) || err == nil && now.SHA256 != f.SHA256 {
			return nil, errTaskFilesChanged
		}
		if err != nil {
			return nil, err
		}
		if err := add(runFilePath(f), content); err != nil {
			return nil, err
		}
	}
	if err := errors.Join(out.Close(), gz.Close()); err != nil {
		return nil, fmt.Errorf("stage mission files: %w", err)
	}
	size, err := staged.Seek(0, io.SeekCurrent)
	if err != nil {
		return nil, fmt.Errorf("stage mission files: %w", err)
	}
	if _, err := staged.Seek(0, io.SeekStart); err != nil {
		return nil, fmt.Errorf("stage mission files: %w", err)
	}
	source := agentstore.RunSource{SHA256: hex.EncodeToString(hash.Sum(nil)), Bytes: size}
	ready, err := h.reserveDevSource(ctx, store, acct, source)
	if err != nil || ready {
		return &source, err
	}
	if err := h.StoreInputArchive(ctx, acct.ID, source, staged); err != nil {
		return nil, fmt.Errorf("store mission files: %w", err)
	}
	return &source, store.CompleteDevSource(ctx, acct.ID, source.SHA256)
}

// changedSince reports whether the run that worked on the claim before this
// one could not have had all of these files. The files it made itself are in
// its workspace.
func changedSince(t agentstore.MissionTaskRun, files []agentstore.MissionFile) bool {
	i := slices.IndexFunc(t.Task.Claims, func(c agentstore.MissionTaskClaim) bool { return c.Number == t.Claim-1 })
	return i < 0 || slices.ContainsFunc(files, func(f agentstore.MissionFile) bool {
		return !madeByRunOf(f, t.Task.Number) && f.CreatedAt.After(t.Task.Claims[i].ClaimedAt)
	})
}

// contentDisposition makes a browser save the file under its name.
func contentDisposition(name string) string {
	if v := mime.FormatMediaType("attachment", map[string]string{"filename": name}); v != "" {
		return v
	}
	return "attachment"
}

// sweepMissionFiles removes the bytes of files no task has any more.
func (h *Handler) sweepMissionFiles(ctx context.Context) error {
	store, err := h.missionFileStore()
	if errors.Is(err, errMissionFilesOff) {
		return nil // no object store on this host
	}
	if err != nil {
		return err
	}
	_, err = store.SweepMissionFiles(ctx, api.AgentMissionFileSweepBatch, h.now(), func(ctx context.Context, account, id string) error {
		if err := h.Files.Delete(ctx, agentartifacts.Key(account, id)); err != nil && !storage.IsNotFound(err) {
			return err
		}
		return nil
	})
	return err
}
