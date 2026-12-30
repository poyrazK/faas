package sandboxes

// adr: 20261228053000 — a named volume's rollback, and its files without a
// session. Listing and downloading read a stored version's chunks with a Go
// ext4 reader: nothing is mounted, and no node is asked. An upload's bytes
// are stored and recorded; agentd has a node write them into a new version.
// Deletes, moves, new directories and comparisons are in volume_edits.go.

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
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
	AbandonSandboxVolumeUpload(ctx context.Context, id string) (bool, error)
	DropSandboxVolumeUpload(ctx context.Context, id string) error
	SandboxVolumeUpload(ctx context.Context, accountID, volumeID, id string) (agentstore.SandboxVolumeUpload, error)
	EditSandboxVolumeFiles(ctx context.Context, accountID, ref string, e agentstore.SandboxVolumeEdit) (agentstore.SandboxVolumeUpload, error)
}

const (
	// volumeOpenTimeout bounds opening a version and finding a path in it,
	// which holds a read: how much of it that takes is up to who wrote it.
	volumeOpenTimeout = 30 * time.Second
	// volumeUploadMode is an upload's mode when it names none.
	volumeUploadMode = 0o644
	// volumeReadWait is how long a request waits for a read before it is
	// told to come back.
	volumeReadWait = 5 * time.Second
	// volumeReadBuffer is what a download reads at once.
	volumeReadBuffer = 1 << 20
)

// volumeReads bounds the volumes apid has open and the reads it makes at
// once, and keeps the chunks they share.
type volumeReads struct {
	once  sync.Once
	slots chan struct{}
	cache *volbackup.ChunkCache
	opens volumeUses
}

func (v *volumeReads) init() {
	v.once.Do(func() {
		v.slots = make(chan struct{}, api.SandboxVolumeReadsMax)
		v.cache = volbackup.NewChunkCache(api.SandboxVolumeReadCacheChunks)
	})
}

// volumeUses counts what runs now, in all and by account.
type volumeUses struct {
	mu        sync.Mutex
	n         int
	byAccount map[string]*volumeUse
}

// volumeUse is an account's: how many run, and its share of the reads.
type volumeUse struct {
	n     int
	slots chan struct{}
}

// enter counts one more of the account; the func it returns ends it. what
// names them in the refusal.
func (v *volumeUses) enter(accountID string, most, perAccount int, what string) (*volumeUse, func(), error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	u := v.byAccount[accountID]
	if u == nil {
		u = &volumeUse{slots: make(chan struct{}, api.SandboxVolumeReadsPerAccount)}
	}
	if u.n >= perAccount {
		return nil, nil, api.ErrCapacity(fmt.Sprintf("the account already has %d volume %s running; retry when one ends", perAccount, what))
	}
	if v.n >= most {
		return nil, nil, api.ErrCapacity("too many volume " + what + " are running; retry in a few seconds")
	}
	if v.byAccount == nil {
		v.byAccount = map[string]*volumeUse{}
	}
	v.byAccount[accountID] = u
	v.n++
	u.n++
	return u, func() {
		v.mu.Lock()
		defer v.mu.Unlock()
		v.n--
		if u.n--; u.n == 0 {
			delete(v.byAccount, accountID)
		}
	}, nil
}

// take waits for one of the account's reads until ctx ends; the func it
// returns gives it back. It is held while chunks are read, never while a
// client is written to.
func (v *volumeReads) take(ctx context.Context, u *volumeUse) (func(), error) {
	v.init()
	select {
	case u.slots <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	select {
	case v.slots <- struct{}{}:
		return func() { <-v.slots; <-u.slots }, nil
	case <-ctx.Done():
		<-u.slots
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

// openVersion is a stored version opened to be read; fs is nil for a volume
// without one.
type openVersion struct {
	id string
	fs *ext4read.FS
}

// withVolume runs fn, which reads and does not write to the client, on the
// version a request names, or the newest. fs is nil for a volume without a
// version. What fn opened may be read, under a read of the use returned,
// until the func returned is called.
func (h *Handler) withVolume(ctx context.Context, store VolumeFileStore, accountID, ref, version string,
	fn func(ctx context.Context, fs *ext4read.FS, at string) error) (*volumeUse, func(), error) {
	return h.withVersions(ctx, store, accountID, ref, []string{version}, func(ctx context.Context, open []openVersion) error {
		return fn(ctx, open[0].fs, open[0].id)
	})
}

// withVersions is withVolume for several versions, which one read opens and
// reads: a second one taken for each could wait for the first forever.
func (h *Handler) withVersions(ctx context.Context, store VolumeFileStore, accountID, ref string, versions []string,
	fn func(ctx context.Context, open []openVersion) error) (*volumeUse, func(), error) {
	ctx, cancel := context.WithTimeout(ctx, volumeOpenTimeout)
	defer cancel()
	use, leave, err := h.volumeReads.opens.enter(accountID, api.SandboxVolumeOpensMax, api.SandboxVolumeOpensPerAccount, "listings and downloads")
	if err != nil {
		return nil, nil, err
	}
	open, done, err := h.openVersions(ctx, store, use, accountID, ref, versions)
	if err != nil {
		leave()
		return nil, nil, err
	}
	err = fn(ctx, open)
	done.read()
	end := func() { done.close(); leave() }
	if err != nil {
		end()
		return nil, nil, err
	}
	return use, end, nil
}

// volumeDone gives back the read of open versions, then the versions.
type volumeDone struct{ read, close func() }

func (h *Handler) openVersions(ctx context.Context, store VolumeFileStore, use *volumeUse, accountID, ref string, versions []string) (open []openVersion, done volumeDone, err error) {
	done = volumeDone{read: func() {}, close: func() {}}
	v, err := store.SandboxNamedVolume(ctx, accountID, ref)
	if err != nil {
		return nil, done, err
	}
	stored := false
	for _, version := range versions {
		if version, err = storedVersion(ctx, store, v, version); err != nil {
			return nil, done, err
		}
		open = append(open, openVersion{id: version})
		stored = stored || version != ""
	}
	if !stored {
		return open, done, nil
	}
	wait, cancel := context.WithTimeout(ctx, volumeReadWait)
	defer cancel()
	if done.read, err = h.volumeReads.take(wait, use); err != nil {
		return nil, done, api.ErrCapacity("too many volume files are being read; retry in a few seconds")
	}
	var vols []*volbackup.Volume
	done.close = func() {
		for _, vol := range vols {
			vol.Close()
		}
	}
	for i := range open {
		if open[i].id == "" {
			continue
		}
		vol, err := volbackup.OpenVolume(ctx, h.Files, h.volumeReads.cache, accountID, v.ID, open[i].id)
		if err == nil {
			vols = append(vols, vol)
			open[i].fs, err = ext4read.Open(ctx, vol)
		}
		if err != nil {
			done.close()
			done.read()
			return nil, done, err
		}
	}
	return open, done, nil
}

// storedVersion is the version a request names, the newest when it names
// none, or "" for a volume without one.
func storedVersion(ctx context.Context, store VolumeFileStore, v agentstore.SandboxNamedVolume, version string) (string, error) {
	if version == "" {
		if v.LatestVersion == nil {
			return "", nil
		}
		return v.LatestVersion.ID, nil
	}
	ok, err := store.StoredSandboxNamedVolumeVersion(ctx, v.ID, version)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", agentstore.ErrNamedVolumeVersionNotFound
	}
	return version, nil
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
	after, err := base64.RawURLEncoding.DecodeString(q.Get("cursor"))
	if err != nil {
		api.WriteProblem(w, api.ErrValidation("cursor is not a next_cursor of this listing"))
		return
	}
	ref, dir := r.PathValue("id"), path.Clean("/"+q.Get("path"))
	out, err := h.listVolume(r.Context(), store, acct.ID, ref, q.Get("version"), dir, string(after), limit)
	if err != nil {
		api.WriteProblem(w, h.volumeFileProblem(acct, "sandbox.volume.files", ref, dir, err))
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

func (h *Handler) listVolume(ctx context.Context, store VolumeFileStore, accountID, ref, version, dir, after string, limit int) (api.SandboxVolumeFileList, error) {
	out := api.SandboxVolumeFileList{Path: dir, Items: []api.SandboxVolumeFile{}}
	_, done, err := h.withVolume(ctx, store, accountID, ref, version, func(ctx context.Context, fs *ext4read.FS, at string) error {
		if out.Version = at; fs != nil {
			return listDir(ctx, fs, dir, after, limit, &out)
		}
		if dir != "/" {
			return ext4read.ErrNotFound
		}
		return nil
	})
	if err != nil {
		return out, err
	}
	done()
	return out, nil
}

func listDir(ctx context.Context, fs *ext4read.FS, dir, after string, limit int, out *api.SandboxVolumeFileList) error {
	entries, more, err := fs.Entries(ctx, dir, after, limit)
	if err != nil {
		return err
	}
	if more {
		// Encoded: a name may be any bytes, and JSON would change them.
		out.NextCursor = base64.RawURLEncoding.EncodeToString([]byte(entries[len(entries)-1].Name))
	}
	for _, e := range entries {
		i, err := fs.EntryInfo(ctx, e)
		if err != nil {
			return err
		}
		out.Items = append(out.Items, volumeFileView(i))
	}
	return nil
}

func volumeFileView(i ext4read.Info) api.SandboxVolumeFile {
	return api.SandboxVolumeFile{Name: i.Name, Type: i.Type, Mode: fmt.Sprintf("%04o", i.Mode), SizeBytes: i.Size, ModifiedAt: i.ModTime, Target: i.Target}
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
	var f *ext4read.File
	var version string
	use, done, err := h.withVolume(ctx, store, acct.ID, ref, r.URL.Query().Get("version"), func(ctx context.Context, fs *ext4read.FS, at string) (err error) {
		if fs == nil {
			return ext4read.ErrNotFound
		}
		version = at
		f, err = fs.OpenFile(ctx, p)
		return err
	})
	if err != nil {
		fail(err)
		return
	}
	defer done()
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
	// ServeContent reads several ranges in a goroutine that outlives a client
	// that leaves: it would read a closed volume, and its panic ends apid.
	// They are answered with the whole file, as RFC 9110 §14.2 allows.
	if strings.Contains(r.Header.Get("Range"), ",") {
		r.Header.Del("Range")
	}
	body := &volumeFileReader{ctx: ctx, reads: &h.volumeReads, use: use, f: f}
	http.ServeContent(w, r, "", time.Time{}, body)
	if body.err != nil {
		// The length is already promised: a cut connection is the only way
		// left to say the file is incomplete.
		panic(http.ErrAbortHandler)
	}
}

// volumeFileReader is a file's bytes for http.ServeContent. It keeps the
// piece it read last, so a slow client neither holds a read nor has a chunk
// fetched again for each few bytes it takes.
type volumeFileReader struct {
	ctx   context.Context
	reads *volumeReads
	use   *volumeUse
	f     *ext4read.File
	off   int64
	buf   []byte
	bufAt int64
	err   error
}

func (r *volumeFileReader) Read(p []byte) (int, error) {
	if r.off >= r.f.Size {
		return 0, io.EOF
	}
	if at := r.off - r.bufAt; at < 0 || at >= int64(len(r.buf)) {
		if err := r.fill(); err != nil {
			r.err = err
			return 0, err
		}
	}
	n := copy(p, r.buf[r.off-r.bufAt:])
	r.off += int64(n)
	return n, nil
}

func (r *volumeFileReader) fill() error {
	release, err := r.reads.take(r.ctx, r.use)
	if err != nil {
		return err
	}
	defer release()
	n := int(min(volumeReadBuffer, r.f.Size-r.off))
	if cap(r.buf) < n {
		r.buf = make([]byte, n)
	}
	r.buf, r.bufAt = r.buf[:n], r.off
	if _, err := r.f.ReadAt(r.ctx, r.buf, r.off); err != nil && !errors.Is(err, io.EOF) {
		r.buf = nil
		return err
	}
	return nil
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
	u, err := h.takeVolumeUpload(ctx, store, acct.ID, ref, p, mode, http.MaxBytesReader(w, r.Body, int64(api.SandboxVolumeUploadMaxBytes)))
	if err != nil {
		api.WriteProblem(w, h.volumeUploadProblem(acct, ref, err))
		return
	}
	if h.Audit != nil {
		h.Audit(ctx, "sandbox.volume.file_uploaded", acct.ID, map[string]any{"volume_id": u.VolumeID, "path": u.Path, "size_bytes": u.SizeBytes})
	}
	httpkit.WriteJSON(w, http.StatusAccepted, uploadView(u))
}

// takeVolumeUpload records and receives an upload, within the uploads apid
// receives at once: each is staged on its disk.
func (h *Handler) takeVolumeUpload(ctx context.Context, store VolumeFileStore, accountID, ref, p string, mode uint32, body io.Reader) (u agentstore.SandboxVolumeUpload, err error) {
	_, leave, err := h.volumeReceives.enter(accountID, api.SandboxVolumeReceivesMax, api.SandboxVolumeReceivesPerAccount, "uploads")
	if err != nil {
		return u, err
	}
	defer leave()
	if u, err = store.BeginSandboxVolumeUpload(ctx, accountID, ref, p, mode); err != nil {
		return u, err
	}
	return h.receiveVolumeUpload(ctx, store, accountID, u, body)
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
		return api.ErrCapacity(fmt.Sprintf("the volume has %d changes waiting to be written; retry in a few seconds", limit.Max))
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
		// An answer lost on its way back may hide that agentd has it: its
		// bytes go only once the upload can no longer be written.
		if mine, dropErr := store.AbandonSandboxVolumeUpload(ctx, u.ID); dropErr != nil || !mine {
			return
		}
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
	out := api.SandboxVolumeUpload{ID: u.ID, VolumeID: u.VolumeID, Operation: u.Operation, Path: u.Path, ToPath: u.ToPath, Recursive: u.Recursive,
		SizeBytes: u.SizeBytes, State: u.State, Version: u.VersionID, Error: u.Error, CreatedAt: u.CreatedAt}
	if u.Operation == api.SandboxVolumeUploadFile {
		out.SHA256 = u.SHA256
	}
	return out
}
