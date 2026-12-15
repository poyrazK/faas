package s3gateway

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"os"

	"github.com/onebox-faas/faas/pkg/api"
)

var jobArtifactStageSlots = make(chan struct{}, api.JobArtifactVerificationSlots)

// stageJobArtifact keeps this exact response private until its length and
// checksum match the durable capability. Read neither a larger body nor
// a different range. The caller meters only the verified outgoing response.
func (h *Handler) stageJobArtifact(w http.ResponseWriter, r *http.Request, req requestContext, response *http.Response) (*os.File, func(), bool) {
	proof := req.credential.URL.JobArtifact
	mismatch := func() {
		writeS3Error(w, http.StatusPreconditionFailed, "PreconditionFailed", "The stored object no longer matches the Job artifact.", r.URL.Path, req.requestID)
	}
	unavailable := func() {
		writeS3Error(w, http.StatusServiceUnavailable, "SlowDown", "Job artifact verification is temporarily unavailable.", r.URL.Path, req.requestID)
	}
	if proof.SizeBytes < 0 || proof.SizeBytes > api.JobArtifactVerificationMaxBytes || response.StatusCode != http.StatusOK ||
		response.ContentLength != proof.SizeBytes || response.Uncompressed || response.Header.Get("Content-Range") != "" {
		mismatch()
		return nil, nil, false
	}
	select {
	case jobArtifactStageSlots <- struct{}{}:
	default:
		unavailable()
		return nil, nil, false
	}
	if !h.reserveSpool(proof.SizeBytes) {
		<-jobArtifactStageSlots
		unavailable()
		return nil, nil, false
	}
	release := func() { h.releaseSpool(proof.SizeBytes); <-jobArtifactStageSlots }
	file, err := os.CreateTemp(h.spoolDir, "gregale-s3-job-artifact-*")
	if err != nil {
		release()
		unavailable()
		return nil, nil, false
	}
	// Unlink before writing, so a crashed process cannot leave plaintext.
	if err = os.Remove(file.Name()); err != nil {
		_ = file.Close()
		release()
		unavailable()
		return nil, nil, false
	}
	cleanup := func() { _ = file.Close(); release() }
	sum := sha256.New()
	body := response.Body
	n, err := io.Copy(io.MultiWriter(file, sum), io.LimitReader(body, proof.SizeBytes+1))
	if err != nil {
		cleanup()
		unavailable()
		return nil, nil, false
	}
	if n != proof.SizeBytes || hex.EncodeToString(sum.Sum(nil)) != proof.SHA256 {
		cleanup()
		mismatch()
		return nil, nil, false
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		cleanup()
		unavailable()
		return nil, nil, false
	}
	return file, cleanup, true
}
