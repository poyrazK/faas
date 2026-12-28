package sandboxes

// adr: 20261228053000 — a named volume's rollback, and its files without a
// session. Listing and downloading read a stored version's chunks with a Go
// ext4 reader: nothing is mounted, and no node is asked. An upload's bytes
// are stored and recorded; agentd has a node write them into a new version.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/ext4read"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/volbackup"
)

// VolumeFileStore rolls volumes back and records uploads.
type VolumeFileStore interface {
	VolumeStore
	RollbackSandboxNamedVolume(ctx context.Context, accountID, ref, versionID string) (agentstore.SandboxNamedVolume, error)
	StoredSandboxNamedVolumeVersion(ctx context.Context, volumeID, versionID string) (bool, error)
	BeginSandboxVolumeUpload(ctx context.Context, accountID, ref, path string, mode uint32) (agentstore.SandboxVolumeUpload, error)
	ReceiveSandboxVolumeUpload(ctx context.Context, accountID, volumeID, id string, size int64, sha256 string) (agentstore.SandboxVolumeUpload, error)
	DropSandboxVolumeUpload(ctx context.Context, id string) error
	SandboxVolumeUpload(ctx context.Context, accountID, volumeID, id string) (agentstore.SandboxVolumeUpload, error)
}

const (
	// volumeListTimeout bounds a listing.
	volumeListTimeout = 30 * time.Second
	// volumeUploadMode is an upload's mode when it names none.
	volumeUploadMode = 0o644
)

// volumeReads bounds the volume reads apid serves at once and keeps the
// chunks they share.
type volumeReads struct {
	once  sync.Once
	slots chan struct{}
	cache *volbackup.ChunkCache
}

// take waits for a slot until ctx ends; the func it returns gives it back.
func (v *volumeReads) take(ctx context.Context) (func(), error) {
	v.once.Do(func() {
		v.slots = make(chan struct{}, api.SandboxVolumeReadsMax)
		v.cache = volbackup.NewChunkCache(api.SandboxVolumeReadCacheChunks)
	})
	select {
	case v.slots <- struct{}{}:
		return func() { <-v.slots }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// volumeFiles returns the store when rollbacks and files are on, or writes
// sandbox_unsupported.
func (h *Handler) volumeFiles(w http.ResponseWriter) (VolumeFileStore, bool) {
	if _, ok := h.volumes(w); !ok {
		return nil, false
	}
	store, ok := h.Store.(VolumeFileStore)
	if !ok || !h.VolumeFiles || h.Files == nil {
		api.WriteProblem(w, api.ErrSandboxUnsupported("volume files", "rolling volumes back and reaching their files without a session is not available on this platform yet"))
		return nil, false
	}
	return store, true
}

// RollbackVolume handles POST /v1/sandbox-volumes/{id}/rollback: a volume no
// session writes becomes one of its stored versions again. That is stored as
// a new version, so nothing is lost: 202, and copy_from_version clears once
// it is.
func (h *Handler) RollbackVolume(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.volumeFiles(w)
	if !ok {
		return
	}
	var body api.RollbackSandboxVolumeRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	if body.Version == "" {
		api.WriteProblem(w, api.ErrValidation("version names one of the volume's stored versions"))
		return
	}
	ref := r.PathValue("id")
	v, err := store.RollbackSandboxNamedVolume(r.Context(), acct.ID, ref, body.Version)
	if err != nil {
		api.WriteProblem(w, h.volumeProblem(acct, "sandbox.volume.rollback", ref, err))
		return
	}
	if v.CopyFromVersionID == "" {
		httpkit.WriteJSON(w, http.StatusOK, volumeView(v)) // already that version
		return
	}
	h.auditVolume(r.Context(), "sandbox.volume.rolled_back", v)
	httpkit.WriteJSON(w, http.StatusAccepted, volumeView(v))
}

// openVolume opens the version a request names, or the newest. fs is nil for
// a volume without a version. The caller closes what it returns.
func (h *Handler) openVolume(ctx context.Context, store VolumeFileStore, accountID, ref, version string) (fs *ext4read.FS, at string, done func(), err error) {
	v, err := store.SandboxNamedVolume(ctx, accountID, ref)
	if err != nil {
		return nil, "", nil, err
	}
	switch {
	case version == "" && v.LatestVersion == nil:
		return nil, "", func() {}, nil
	case version == "":
		version = v.LatestVersion.ID
	default:
		ok, err := store.StoredSandboxNamedVolumeVersion(ctx, v.ID, version)
		if err != nil {
			return nil, "", nil, err
		}
		if !ok {
			return nil, "", nil, agentstore.ErrNamedVolumeVersionNotFound
		}
	}
	release, err := h.volumeReads.take(ctx)
	if err != nil {
		return nil, "", nil, api.ErrCapacity("too many volume files are being read; retry in a few seconds")
	}
	vol, err := volbackup.OpenVolume(ctx, h.Files, h.volumeReads.cache, accountID, v.ID, version)
	if err != nil {
		release()
		return nil, "", nil, err
	}
	done = func() { vol.Close(); release() }
	if fs, err = ext4read.Open(ctx, vol); err != nil {
		done()
		return nil, "", nil, err
	}
	return fs, version, done, nil
}

// volumeFileProblem maps what reading a volume's files may meet.
func (h *Handler) volumeFileProblem(acct state.Account, operation, ref, p string, err error) *api.Problem {
	unreadable := func(detail string) *api.Problem {
		return api.NewProblem(http.StatusUnprocessableEntity, api.CodeSandboxVolumeFileUnreadable, "Sandbox volume file unreadable", detail)
	}
	switch {
	case errors.Is(err, ext4read.ErrNotFound), errors.Is(err, ext4read.ErrNotDirectory) && operation == volumeDownload:
		return api.NewProblem(http.StatusNotFound, api.CodeSandboxVolumeFileNotFound, "Sandbox volume file not found",
			fmt.Sprintf("the version has nothing at %s", p))
	case errors.Is(err, ext4read.ErrNotDirectory):
		return unreadable(p + " is not a directory")
	case errors.Is(err, ext4read.ErrNotRegular):
		return unreadable(p + " is a directory, a symlink or a special file; name the file itself")
	case errors.Is(err, ext4read.ErrCorrupt), errors.Is(err, ext4read.ErrUnsupported), errors.Is(err, ext4read.ErrTooLarge):
		return unreadable("this version's filesystem cannot be read here; attach the volume to a session instead")
	case storage.IsNotFound(err):
		// The sweep deleted the version meanwhile.
		return namedVolumeStoreProblem(agentstore.ErrNamedVolumeVersionNotFound)
	case errors.Is(err, context.DeadlineExceeded):
		return api.ErrCapacity("reading the volume took too long; retry in a few seconds")
	}
	return h.volumeProblem(acct, operation, ref, err)
}

const volumeDownload = "sandbox.volume.download"

// ListVolumeFiles handles GET /v1/sandbox-volumes/{id}/files:list: one
// directory of a stored version, by name.
func (h *Handler) ListVolumeFiles(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.volumeFiles(w)
	if !ok {
		return
	}
	q := r.URL.Query()
	limit := api.SandboxVolumeListMax
	if raw := q.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > api.SandboxVolumeListMax {
			api.WriteProblem(w, api.ErrValidation(fmt.Sprintf("limit must be 1 to %d", api.SandboxVolumeListMax)))
			return
		}
		limit = n
	}
	ref, dir := r.PathValue("id"), path.Clean("/"+q.Get("path"))
	ctx, cancel := context.WithTimeout(r.Context(), volumeListTimeout)
	defer cancel()
	out, err := h.listVolume(ctx, store, acct.ID, ref, q.Get("version"), dir, q.Get("cursor"), limit)
	if err != nil {
		api.WriteProblem(w, h.volumeFileProblem(acct, "sandbox.volume.files", ref, dir, err))
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

func (h *Handler) listVolume(ctx context.Context, store VolumeFileStore, accountID, ref, version, dir, cursor string, limit int) (api.SandboxVolumeFileList, error) {
	out := api.SandboxVolumeFileList{Path: dir, Items: []api.SandboxVolumeFile{}}
	fs, at, done, err := h.openVolume(ctx, store, accountID, ref, version)
	if err != nil {
		return out, err
	}
	defer done()
	if out.Version = at; fs == nil {
		if dir != "/" {
			return out, ext4read.ErrNotFound
		}
		return out, nil
	}
	entries, err := fs.Entries(ctx, dir)
	if err != nil {
		return out, err
	}
	slices.SortFunc(entries, func(a, b ext4read.Entry) int { return strings.Compare(a.Name, b.Name) })
	from, _ := slices.BinarySearchFunc(entries, cursor, func(e ext4read.Entry, c string) int {
		if e.Name <= c {
			return -1
		}
		return 1
	})
	entries = entries[from:]
	if len(entries) > limit {
		entries = entries[:limit]
		out.NextCursor = entries[limit-1].Name
	}
	for _, e := range entries {
		i, err := fs.EntryInfo(ctx, e)
		if err != nil {
			return out, err
		}
		out.Items = append(out.Items, api.SandboxVolumeFile{Name: i.Name, Type: i.Type, Mode: fmt.Sprintf("%04o", i.Mode),
			SizeBytes: i.Size, ModifiedAt: i.ModTime, Target: i.Target})
	}
	return out, nil
}

// DownloadVolumeFile handles GET /v1/sandbox-volumes/{id}/files: one file of
// a stored version, whole or a byte range.
func (h *Handler) DownloadVolumeFile(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.volumeFiles(w)
	if !ok {
		return
	}
	ref, p := r.PathValue("id"), path.Clean("/"+r.URL.Query().Get("path"))
	ctx, cancel := context.WithTimeout(r.Context(), api.SandboxArchiveDownloadTimeout(int64(api.SandboxVolumeDownloadMaxBytes)))
	defer cancel()
	fail := func(err error) { api.WriteProblem(w, h.volumeFileProblem(acct, volumeDownload, ref, p, err)) }
	fs, version, done, err := h.openVolume(ctx, store, acct.ID, ref, r.URL.Query().Get("version"))
	if err == nil && fs == nil {
		err = ext4read.ErrNotFound
	}
	if err != nil {
		fail(err)
		return
	}
	defer done()
	f, err := fs.OpenFile(ctx, p)
	if err != nil {
		fail(err)
		return
	}
	if f.Size > int64(api.SandboxVolumeDownloadMaxBytes) {
		api.WriteProblem(w, api.NewProblem(http.StatusRequestEntityTooLarge, api.CodeSandboxVolumeFileTooLarge, "Sandbox volume file too large",
			fmt.Sprintf("the file is %d bytes; without a session at most %d are served. Attach the volume to a session instead", f.Size, int64(api.SandboxVolumeDownloadMaxBytes))))
		return
	}
	deadline, _ := ctx.Deadline()
	_ = http.NewResponseController(w).SetWriteDeadline(deadline)
	tag := sha256.Sum256([]byte(p))
	hd := w.Header()
	hd.Set("Cache-Control", "private, no-store")
	hd.Set("Content-Type", "application/octet-stream")
	hd.Set("Content-Disposition", "attachment")
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("ETag", strconv.Quote(version+"-"+hex.EncodeToString(tag[:8])))
	hd.Set(api.SandboxVolumeVersionHeader, version)
	body := &volumeFileReader{ctx: ctx, f: f}
	http.ServeContent(w, r, "", time.Time{}, body)
	if body.err != nil {
		// The length is already promised: a cut connection is the only way
		// left to say the file is incomplete.
		panic(http.ErrAbortHandler)
	}
}

// volumeFileReader is a file's bytes for http.ServeContent.
type volumeFileReader struct {
	ctx context.Context
	f   *ext4read.File
	off int64
	err error
}

func (r *volumeFileReader) Read(p []byte) (int, error) {
	n, err := r.f.ReadAt(r.ctx, p, r.off)
	r.off += int64(n)
	if err != nil && !errors.Is(err, io.EOF) {
		r.err = err
	}
	return n, err
}

func (r *volumeFileReader) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekCurrent:
		offset += r.off
	case io.SeekEnd:
		offset += r.f.Size
	}
	if offset < 0 {
		return 0, errors.New("sandbox volume file: negative offset")
	}
	r.off = offset
	return offset, nil
}

// UploadVolumeFile handles PUT /v1/sandbox-volumes/{id}/files: one file for a
// volume no session writes. 202 once its bytes are kept; it is in the volume
// once the upload is applied.
func (h *Handler) UploadVolumeFile(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.volumeFiles(w)
	if !ok {
		return
	}
	q := r.URL.Query()
	p, mode, prob := volumeUploadTarget(q.Get("path"), q.Get("mode"), r.ContentLength)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), api.SandboxSourceUploadTimeout)
	defer cancel()
	deadline, _ := ctx.Deadline()
	controller := http.NewResponseController(w)
	_ = controller.SetReadDeadline(deadline)
	_ = controller.SetWriteDeadline(deadline.Add(5 * time.Second))
	ref := r.PathValue("id")
	u, err := store.BeginSandboxVolumeUpload(ctx, acct.ID, ref, p, mode)
	if err == nil {
		u, err = h.receiveVolumeUpload(ctx, store, acct.ID, u, http.MaxBytesReader(w, r.Body, int64(api.SandboxVolumeUploadMaxBytes)))
	}
	if err != nil {
		api.WriteProblem(w, h.volumeUploadProblem(acct, ref, err))
		return
	}
	if h.Audit != nil {
		h.Audit(ctx, "sandbox.volume.file_uploaded", acct.ID, map[string]any{"volume_id": u.VolumeID, "path": u.Path, "size_bytes": u.SizeBytes})
	}
	httpkit.WriteJSON(w, http.StatusAccepted, uploadView(u))
}

func volumeUploadTarget(rawPath, rawMode string, length int64) (string, uint32, *api.Problem) {
	if !strings.HasPrefix(rawPath, "/") {
		rawPath = "/" + rawPath
	}
	if detail := api.SandboxVolumeUploadPathProblem(rawPath); detail != "" {
		return "", 0, api.ErrValidation(detail)
	}
	if length > int64(api.SandboxVolumeUploadMaxBytes) {
		return "", 0, volumeUploadTooLarge()
	}
	if rawMode == "" {
		return rawPath, volumeUploadMode, nil
	}
	mode, err := strconv.ParseUint(rawMode, 8, 32)
	if err != nil || mode > 0o777 {
		return "", 0, api.ErrValidation("mode is permission bits in octal, such as 0644")
	}
	return rawPath, uint32(mode), nil
}

func volumeUploadTooLarge() *api.Problem {
	return api.NewProblem(http.StatusRequestEntityTooLarge, api.CodeSandboxVolumeFileTooLarge, "Sandbox volume file too large",
		fmt.Sprintf("an upload without a session is at most %d bytes; write larger files from a session that attaches the volume", api.SandboxVolumeUploadMaxBytes))
}

func (h *Handler) volumeUploadProblem(acct state.Account, ref string, err error) *api.Problem {
	var tooLarge *http.MaxBytesError
	var limit *agentstore.LimitError
	switch {
	case errors.As(err, &tooLarge):
		return volumeUploadTooLarge()
	case errors.As(err, &limit):
		return api.ErrCapacity(fmt.Sprintf("the volume has %d uploads waiting to be written; retry in a few seconds", limit.Max))
	case errors.Is(err, os.ErrDeadlineExceeded), errors.Is(err, context.DeadlineExceeded):
		return api.ErrCapacity("the upload timed out")
	case errors.Is(err, io.ErrUnexpectedEOF):
		return api.ErrValidation("the upload ended before its Content-Length")
	}
	return h.volumeProblem(acct, "sandbox.volume.upload", ref, err)
}

// receiveVolumeUpload stores an upload's bytes and hands it to agentd; one
// that fails is forgotten.
func (h *Handler) receiveVolumeUpload(ctx context.Context, store VolumeFileStore, accountID string, u agentstore.SandboxVolumeUpload, body io.Reader) (out agentstore.SandboxVolumeUpload, err error) {
	key, stored := volbackup.UploadKey(accountID, u.ID), false
	defer func() {
		if err == nil {
			return
		}
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		if stored && h.Files.Delete(ctx, key) != nil {
			return // agentd's sweep deletes both
		}
		_ = store.DropSandboxVolumeUpload(ctx, u.ID)
	}()
	file, err := os.CreateTemp("", "gregale-volume-upload-*")
	if err != nil {
		return u, fmt.Errorf("stage volume upload: %w", err)
	}
	defer func() { _ = os.Remove(file.Name()) }()
	defer func() { _ = file.Close() }()
	sum := sha256.New()
	size, err := io.Copy(io.MultiWriter(file, sum), body)
	if err != nil {
		return u, err
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return u, fmt.Errorf("stage volume upload: %w", err)
	}
	stored = true
	if err := h.Files.Put(ctx, key, file); err != nil {
		return u, fmt.Errorf("store volume upload: %w", err)
	}
	return store.ReceiveSandboxVolumeUpload(ctx, accountID, u.VolumeID, u.ID, size, hex.EncodeToString(sum.Sum(nil)))
}

// GetVolumeUpload handles GET /v1/sandbox-volumes/{id}/uploads/{upload_id}.
func (h *Handler) GetVolumeUpload(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.volumeFiles(w)
	if !ok {
		return
	}
	ref := r.PathValue("id")
	v, err := store.SandboxNamedVolume(r.Context(), acct.ID, ref)
	var u agentstore.SandboxVolumeUpload
	if err == nil {
		u, err = store.SandboxVolumeUpload(r.Context(), acct.ID, v.ID, r.PathValue("upload_id"))
	}
	if errors.Is(err, agentstore.ErrVolumeUploadNotFound) || err == nil && u.State == "receiving" {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeSandboxVolumeFileNotFound, "Sandbox volume upload not found",
			fmt.Sprintf("the volume has no such upload; a finished one is listed for %d hours", api.SandboxVolumeUploadKeepHours)))
		return
	}
	if err != nil {
		api.WriteProblem(w, h.volumeProblem(acct, "sandbox.volume.upload.read", ref, err))
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, uploadView(u))
}

func uploadView(u agentstore.SandboxVolumeUpload) api.SandboxVolumeUpload {
	return api.SandboxVolumeUpload{ID: u.ID, VolumeID: u.VolumeID, Path: u.Path, SizeBytes: u.SizeBytes, SHA256: u.SHA256,
		State: u.State, Version: u.VersionID, Error: u.Error, CreatedAt: u.CreatedAt}
}
