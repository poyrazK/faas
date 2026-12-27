package agentoffers

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// Files a customer sends along with a run or a conversation (ADR-20261222164500
// amendment 9). One upload becomes one archive, made here and never by the
// customer, and reaches the run's VM on its input drive as a dev run's
// working files do.

// FileStore records the uploads.
type FileStore interface {
	ReserveCustomerFiles(ctx context.Context, accountID, tenantID string, in agentstore.NewCustomerFiles) (agentstore.CustomerFiles, error)
	CompleteCustomerFiles(ctx context.Context, id string) error
	AbandonCustomerFiles(ctx context.Context, id string) error
	SweepCustomerFiles(ctx context.Context, limit int, remove agentstore.DevSourceRemover) (int, error)
}

const (
	uploadField    = "file"
	uploadTimeout  = 3 * time.Minute
	abandonTimeout = 5 * time.Second
	uploadOverhead = 256 << 10 // multipart headers
	fileSweepBatch = 50
)

func filesInvalid(status int, detail string) *api.Problem {
	return api.NewProblem(status, api.CodeAgentFilesInvalid, "Files not accepted", detail)
}

// UploadSelfFiles handles
// POST /v1/platform-tenant-self/agents/{agent}/files, a multipart/form-data
// body with one part named "file" for each file.
func (s *Service) UploadSelfFiles(w http.ResponseWriter, r *http.Request, acct state.Account) {
	c, ok := s.customer(w, r, acct)
	if !ok {
		return
	}
	if !s.pages.uploads.allow(c.tenantID, api.AgentCustomerUploadsPerMinute) {
		api.WriteProblem(w, api.NewProblem(http.StatusTooManyRequests, api.CodeAPIRateLimited, "Too many uploads", "wait a minute before you send more files").
			WithHeader("Retry-After", busyRetrySec))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), uploadTimeout)
	defer cancel()
	deadline, _ := ctx.Deadline()
	controller := http.NewResponseController(w)
	_ = controller.SetReadDeadline(deadline)
	_ = controller.SetWriteDeadline(deadline.Add(5 * time.Second))
	r.Body = http.MaxBytesReader(w, r.Body, api.AgentCustomerFileBytesMax+uploadOverhead)
	up, prob := readUpload(r)
	defer up.close()
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	saved, err := c.storeUpload(ctx, up)
	if err != nil {
		c.fail(ctx, "customer_agent_files.create", err)
		return
	}
	s.Host.Audit(ctx, "agent_files.uploaded", acct.ID, map[string]any{"files_id": saved.ID, "agent": c.agent, "tenant_id": c.tenantID,
		"files": len(up.files), "bytes": up.source.Bytes, "by": "tenant"})
	c.write(http.StatusCreated, api.CustomerAgentFiles{ID: saved.ID, Files: filesJSON(up.files), ExpiresAt: saved.ExpiresAt})
}

func filesJSON(files []agentstore.SentFile) []api.CustomerAgentFile {
	var out []api.CustomerAgentFile
	for _, f := range files {
		out = append(out, api.CustomerAgentFile{Name: f.Name, Size: f.Size})
	}
	return out
}

// storeUpload records the upload before its archive is stored, so the sweep
// finds every archive.
func (c customer) storeUpload(ctx context.Context, up *upload) (agentstore.CustomerFiles, error) {
	saved, err := c.store.ReserveCustomerFiles(ctx, c.acct.ID, c.tenantID, agentstore.NewCustomerFiles{Agent: c.agent, Source: up.source, Files: up.files,
		TTL: api.AgentCustomerFileTTLSec * time.Second, TenantBytes: api.AgentCustomerFileBytesPerTenant,
		AccountBytes: api.AgentCustomerFileBytesPerAccount[c.acct.Plan.PlanIndex()]})
	if err != nil {
		return saved, err
	}
	if err := c.storeArchive(ctx, saved.ID, up); err != nil {
		// ctx may be what ended the upload.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), abandonTimeout)
		defer cancel()
		return saved, errors.Join(err, c.store.AbandonCustomerFiles(ctx, saved.ID))
	}
	return saved, nil
}

func (c customer) storeArchive(ctx context.Context, id string, up *upload) error {
	if _, err := up.archive.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("rewind the upload's archive: %w", err)
	}
	if err := c.s.Host.StoreRunFiles(ctx, c.acct.ID, up.source, up.archive); err != nil {
		return fmt.Errorf("store the upload's archive: %w", err)
	}
	return c.store.CompleteCustomerFiles(ctx, id)
}

// upload is the archive of one upload, in a temporary file.
type upload struct {
	archive *os.File
	files   []agentstore.SentFile
	source  agentstore.RunSource
}

func (u *upload) close() {
	if u.archive != nil {
		discard(u.archive)
	}
}

func discard(f *os.File) { _ = f.Close(); _ = os.Remove(f.Name()) }

// readUpload reads the request's files into one archive.
func readUpload(r *http.Request) (*upload, *api.Problem) {
	up := &upload{}
	parts, err := r.MultipartReader()
	if err != nil {
		return up, api.ErrValidation(`send the files as multipart/form-data, each in a part named "file"`)
	}
	// A tar entry starts with its size, which a part does not say: each file
	// is staged first.
	staged, err := os.CreateTemp("", "gregale-agent-file-*")
	if err == nil {
		defer discard(staged)
		up.archive, err = os.CreateTemp("", "gregale-agent-files-*")
	}
	if err != nil {
		return up, api.ErrCapacity("could not stage the files")
	}
	hash := sha256.New()
	size := &counter{}
	archive := newArchive(io.MultiWriter(up.archive, hash, size))
	if prob := up.readParts(parts, staged, archive); prob != nil {
		return up, prob
	}
	if err := archive.Close(); err != nil {
		return up, api.ErrCapacity("could not stage the files")
	}
	up.source = agentstore.RunSource{SHA256: hex.EncodeToString(hash.Sum(nil)), Bytes: size.n}
	return up, nil
}

type counter struct{ n int64 }

func (c *counter) Write(p []byte) (int, error) { c.n += int64(len(p)); return len(p), nil }

// archive is a tar.gz whose digest no other upload shares, so removing one
// never removes another's.
type archive struct {
	*tar.Writer
	gz *gzip.Writer
}

func newArchive(w io.Writer) archive {
	gz, _ := gzip.NewWriterLevel(w, gzip.BestSpeed) // the level is valid
	gz.Comment = uuid.NewString()
	return archive{Writer: tar.NewWriter(gz), gz: gz}
}

func (a archive) Close() error { return errors.Join(a.Writer.Close(), a.gz.Close()) }

func (u *upload) readParts(parts *multipart.Reader, staged *os.File, out archive) *api.Problem {
	var total int64
	seen := map[string]bool{}
	for {
		part, err := parts.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return uploadReadProblem(err)
		}
		if part.FormName() != uploadField {
			return api.ErrValidation(`each part must be a file and be named "file"`)
		}
		name := part.FileName()
		if prob := sentFileName(name); prob != nil {
			return prob
		}
		if seen[name] {
			return filesInvalid(http.StatusUnprocessableEntity, fmt.Sprintf("two files are named %q; give each its own name", name))
		}
		if seen[name] = true; len(seen) > api.AgentCustomerFilesMax {
			return filesInvalid(http.StatusUnprocessableEntity, fmt.Sprintf("send at most %d files at once", api.AgentCustomerFilesMax))
		}
		n, prob := stage(staged, part)
		if prob != nil {
			return prob
		}
		if total += n; total > api.AgentCustomerFileBytesMax {
			return filesTooLarge()
		}
		if err := out.add(name, staged, n); err != nil {
			return api.ErrCapacity("could not stage the files")
		}
		u.files = append(u.files, agentstore.SentFile{Name: name, Size: n})
	}
	if len(u.files) == 0 {
		return api.ErrValidation(`send at least one file, in a part named "file"`)
	}
	return nil
}

func (a archive) add(name string, staged *os.File, size int64) error {
	// The archive's first folder is dropped when the run's VM unpacks it.
	if err := a.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: "upload/" + agentrunproto.CustomerFilesDir + "/" + name, Mode: 0o644, Size: size}); err != nil {
		return err
	}
	_, err := io.Copy(a.Writer, io.LimitReader(staged, size))
	return err
}

// stage writes one file to the start of staged and returns its size.
func stage(staged *os.File, part io.Reader) (int64, *api.Problem) {
	if err := errors.Join(staged.Truncate(0), rewind(staged)); err != nil {
		return 0, api.ErrCapacity("could not stage the files")
	}
	n, err := io.Copy(staged, part)
	var local *os.PathError
	if errors.As(err, &local) {
		return 0, api.ErrCapacity("could not stage the files")
	}
	if err != nil {
		return 0, uploadReadProblem(err)
	}
	if err := rewind(staged); err != nil {
		return 0, api.ErrCapacity("could not stage the files")
	}
	return n, nil
}

func rewind(f *os.File) error { _, err := f.Seek(0, io.SeekStart); return err }

func uploadReadProblem(err error) *api.Problem {
	var large *http.MaxBytesError
	if errors.As(err, &large) {
		return filesTooLarge()
	}
	return api.ErrValidation("the upload ended early or is not valid multipart/form-data")
}

func filesTooLarge() *api.Problem {
	return filesInvalid(http.StatusRequestEntityTooLarge, fmt.Sprintf("the files may hold at most %d MB together", api.AgentCustomerFileBytesMax>>20))
}

// sentFileName accepts a plain file name. The multipart reader has dropped
// any folders already.
func sentFileName(name string) *api.Problem {
	if name == "" || len(name) > api.AgentCustomerFileNameMaxBytes || !utf8.ValidString(name) || strings.HasPrefix(name, ".") || strings.ContainsAny(name, `/\`) ||
		strings.ContainsFunc(name, unicode.IsControl) {
		return filesInvalid(http.StatusUnprocessableEntity,
			fmt.Sprintf("each file needs a plain name of at most %d bytes, without folders and not starting with a dot", api.AgentCustomerFileNameMaxBytes))
	}
	return nil
}

// CleanUp removes uploads past their time and forgets old announced limits.
func (s *Service) CleanUp(ctx context.Context) {
	s.SweepFiles(ctx)
	if store := s.Host.Offers(); store != nil && ctx.Err() == nil {
		if err := store.PruneCustomerLimits(ctx); err != nil {
			s.Host.Log().Warn("agent offers: prune announced limits", "err", err)
		}
	}
}

// SweepFiles removes the uploads past their time and returns how many. Any
// number of hosts may call it at once.
func (s *Service) SweepFiles(ctx context.Context) int {
	store, total := s.Host.Offers(), 0
	for store != nil && ctx.Err() == nil {
		n, err := store.SweepCustomerFiles(ctx, fileSweepBatch, s.Host.RemoveRunFiles)
		total += n
		if err != nil {
			s.Host.Log().Warn("agent offers: remove old uploads", "err", err)
			break
		}
		if n < fileSweepBatch {
			break
		}
	}
	return total
}
