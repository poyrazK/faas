package objectnode

import (
	"context"
	"io"
	"os"
	"sync/atomic"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"golang.org/x/time/rate"
)

// ReplicaVerificationProgress describes the active scan. BytesRead includes
// bytes read from a file whose checksum has yet to be verified.
type ReplicaVerificationProgress struct {
	Phase         string  `json:"phase"`
	ElapsedMS     float64 `json:"elapsed_ms"`
	FilesVerified int     `json:"files_verified"`
	BytesVerified int64   `json:"bytes_verified"`
	BytesRead     int64   `json:"bytes_read"`
	FilesReused   int     `json:"files_reused,omitempty"`
	BytesReused   int64   `json:"bytes_reused,omitempty"`
}

type replicaVerificationScan struct {
	started   time.Time
	next      time.Time
	observe   func(ReplicaVerificationProgress)
	limiter   *rate.Limiter
	bytesRead atomic.Int64
}

const replicaVerificationProgressInterval = time.Second

func newReplicaVerificationScan(started time.Time, options ReplicaPreflightOptions) *replicaVerificationScan {
	if options.VerifyProgress == nil && options.VerifyBytesPerSecond == 0 {
		return nil
	}
	scan := &replicaVerificationScan{started: started, observe: options.VerifyProgress}
	if limit := options.VerifyBytesPerSecond; limit > 0 {
		// Even at a low rate, reserve at most one second of work per read.
		burst := min(int(limit), api.ObjectNodeBackupBufferBytes)
		scan.limiter = rate.NewLimiter(rate.Limit(limit), burst)
	}
	return scan
}

func (s *replicaVerificationScan) emit(report *ReplicaDataVerification, immediate bool) {
	if s == nil || s.observe == nil {
		return
	}
	now := time.Now()
	if !immediate && now.Before(s.next) {
		return
	}
	s.next = now.Add(replicaVerificationProgressInterval)
	s.observe(ReplicaVerificationProgress{
		Phase: report.Phase, ElapsedMS: float64(now.Sub(s.started)) / float64(time.Millisecond),
		FilesVerified: report.FilesVerified, BytesVerified: report.BytesVerified, BytesRead: s.bytesRead.Load(),
		FilesReused: report.FilesReused, BytesReused: report.BytesReused,
	})
}

func (s *replicaVerificationScan) observeCatalog(visit directoryVisitor, report *ReplicaDataVerification) directoryVisitor {
	if s == nil || s.observe == nil {
		return visit
	}
	return func(path string, fn func(os.DirEntry) error) error {
		return visit(path, func(entry os.DirEntry) error {
			s.emit(report, false)
			return fn(entry)
		})
	}
}

func (s *replicaVerificationScan) wrapReader(ctx context.Context, report *ReplicaDataVerification) func(io.Reader) io.Reader {
	if s == nil {
		return nil
	}
	return func(reader io.Reader) io.Reader {
		if s.limiter != nil {
			reader = pacedReplicaReader{ctx: ctx, reader: reader, burst: s.limiter.Burst(), wait: s.limiter.WaitN}
		}
		if s.observe != nil {
			reader = verificationProgressReader{reader: reader, scan: s, report: report}
		}
		return reader
	}
}

type verificationProgressReader struct {
	reader io.Reader
	scan   *replicaVerificationScan
	report *ReplicaDataVerification
}

func (r verificationProgressReader) Read(p []byte) (int, error) {
	n, err := r.reader.Read(p)
	if n > 0 {
		r.scan.bytesRead.Add(int64(n))
		// With parallel reads, only the coordinator publishes progress.
		if r.report != nil {
			r.scan.emit(r.report, false)
		}
	}
	return n, err
}
