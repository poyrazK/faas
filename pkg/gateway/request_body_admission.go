package gateway

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const requestBodyMemoryThreshold int64 = 1 << 20

// admittedFileBody owns a request spool file. Closing the forwarded request
// body releases the descriptor and removes the file on every proxy exit path.
type admittedFileBody struct {
	*os.File
	path  string
	lease *requestBodyLease
}

func (b *admittedFileBody) Close() error {
	err := b.File.Close()
	removeErr := os.Remove(b.path)
	b.lease.release()
	if err != nil {
		return err
	}
	if removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
		return removeErr
	}
	return nil
}

// admitRequestBody receives the complete bounded request body before wake and
// capacity admission. Bodies up to 1 MiB stay in memory; larger bodies spill
// to an owner-cleaned temporary file so Scale's 250 MiB contract does not turn
// into equivalent gateway heap pressure.
//
// This phase has its own size-derived total deadline and a sliding idle read
// deadline. The app execution budget is stamped only after this function and
// platform wake/capacity selection have completed.
//
// Spooled bytes count against spoolBudget, node-wide and per client; a body
// that would exceed it is refused with 503 and Retry-After.
func admitRequestBody(w http.ResponseWriter, r *http.Request, app App, spoolBudget *requestBodyBudget) bool {
	if nativeGRPCBody(r, app) {
		// Native gRPC exchanges messages before request EOF. Existing plan and
		// edge readers enforce size limits incrementally; this body cannot be
		// spooled or made replayable before dispatch. ADR-428.
		_ = http.NewResponseController(w).EnableFullDuplex()
		return false
	}
	limit := app.Plan.MaxRequestBodyBytes()
	allowance := app.Plan.RequestUploadTimeout()
	if r.ContentLength >= 0 && r.ContentLength <= limit {
		allowance = api.RequestUploadTimeoutForBytes(r.ContentLength)
	}
	return admitRequestBodyBudgeted(w, r, limit, allowance, spoolBudget, requestBodyOwner(app))
}

// nativeGRPCBody reports a gRPC request to a gRPC app, whose messages flow
// both ways before the request body ends (ADR-428).
func nativeGRPCBody(r *http.Request, app App) bool {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return app.AppProtocol == api.AppProtocolGRPC && err == nil &&
		(mediaType == "application/grpc" || strings.HasPrefix(mediaType, "application/grpc+"))
}

// writeRequestBodyReadError answers a request whose body could not be read:
// too large, over the request budget, too slow, or cut short.
func writeRequestBodyReadError(w http.ResponseWriter, r *http.Request, readErr error, timedOut bool, allowance time.Duration) {
	var maxErr *http.MaxBytesError
	var netErr net.Error
	switch {
	case trafficRevocationCause(r.Context()) != nil:
		writeTrafficRevocationError(w, r, trafficRevocationCause(r.Context()))
	case errors.As(readErr, &maxErr):
		api.WriteProblem(w, api.ErrRequestBodyTooLarge(maxErr.Limit, maxErr.Limit+1))
	case requestBudgetExpired(r.Context()):
		writeRequestBudgetExceededForRequest(w, r)
	case timedOut || (errors.As(readErr, &netErr) && netErr.Timeout()):
		api.WriteProblem(w, api.ErrRequestUploadTimeout(allowance))
	default:
		api.WriteProblem(w, api.ErrRequestBodyReadFailed())
	}
}

func admitRequestBodyWithin(w http.ResponseWriter, r *http.Request, limit int64, allowance time.Duration) bool {
	return admitRequestBodyBudgeted(w, r, limit, allowance, nil, "")
}

func admitRequestBodyBudgeted(w http.ResponseWriter, r *http.Request, limit int64, allowance time.Duration, spoolBudget *requestBodyBudget, owner string) bool {
	defer measureTrafficPhase(r.Context(), trafficBody)()
	if r.Body == nil || r.Body == http.NoBody || isUpgradeRequest(r) {
		return false
	}

	original := r.Body
	expectedLength := r.ContentLength
	uploadCtx, cancel := context.WithTimeout(r.Context(), allowance)
	defer cancel()
	reader, stopReader := newCtxReader(uploadCtx, original)
	defer stopReader()

	controller := http.NewResponseController(w)
	defer func() { _ = controller.SetReadDeadline(time.Time{}) }()

	// memory grows with the bytes received. Reserving the declared length up
	// front let a client that stalls after its headers pin the buffer for the
	// whole upload allowance.
	var memory bytes.Buffer
	var spool *os.File
	var lease *requestBodyLease
	cleanupSpool := func() {
		if spool != nil {
			path := spool.Name()
			_ = spool.Close()
			_ = os.Remove(path)
		}
		lease.release()
	}

	var total int64
	buf := make([]byte, 32*1024)
	for {
		readDeadline := time.Now().Add(api.RequestUploadIdleTimeout)
		if totalDeadline, ok := uploadCtx.Deadline(); ok && totalDeadline.Before(readDeadline) {
			readDeadline = totalDeadline
		}
		_ = controller.SetReadDeadline(readDeadline)

		n, readErr := reader.Read(buf)
		if n > 0 {
			total += int64(n)
			if total > limit {
				cleanupSpool()
				_ = original.Close()
				api.WriteProblem(w, api.ErrRequestBodyTooLarge(limit, total))
				return true
			}
			if spool == nil && total > requestBodyMemoryThreshold {
				var ok bool
				if lease, ok = spoolBudget.lease(requestBodyClient(r), owner); !ok || !lease.grow(int64(memory.Len())) {
					cleanupSpool()
					_ = original.Close()
					api.WriteProblem(w, api.ErrRequestBodyBudget())
					return true
				}
				var err error
				spool, err = os.CreateTemp("", "gregale-request-body-*")
				if err != nil {
					lease.release()
					_ = original.Close()
					api.WriteProblem(w, api.ErrInternal("request body admission storage is unavailable"))
					return true
				}
				if _, err = spool.Write(memory.Bytes()); err != nil {
					cleanupSpool()
					_ = original.Close()
					api.WriteProblem(w, api.ErrInternal("request body admission storage is unavailable"))
					return true
				}
				memory.Reset()
			}
			var writeErr error
			if spool != nil && !lease.grow(int64(n)) {
				cleanupSpool()
				_ = original.Close()
				api.WriteProblem(w, api.ErrRequestBodyBudget())
				return true
			}
			if spool != nil {
				_, writeErr = spool.Write(buf[:n])
			} else {
				_, writeErr = memory.Write(buf[:n])
			}
			if writeErr != nil {
				cleanupSpool()
				_ = original.Close()
				api.WriteProblem(w, api.ErrInternal("request body admission storage is unavailable"))
				return true
			}
		}
		if readErr == nil {
			continue
		}
		if trafficRevocationCause(r.Context()) != nil {
			cleanupSpool()
			_ = original.Close()
			writeTrafficRevocationError(w, r, trafficRevocationCause(r.Context()))
			return true
		}
		if errors.Is(readErr, io.EOF) {
			if expectedLength >= 0 && total != expectedLength {
				cleanupSpool()
				_ = original.Close()
				api.WriteProblem(w, api.ErrRequestBodyReadFailed())
				return true
			}
			break
		}

		cleanupSpool()
		_ = original.Close()
		writeRequestBodyReadError(w, r, readErr, errors.Is(uploadCtx.Err(), context.DeadlineExceeded), allowance)
		return true
	}

	_ = original.Close()
	// GetBody makes the admitted body replayable (ADR-201 §1). Both backing
	// stores are already rewindable, so retry costs no extra buffering and no
	// extra memory ceiling: these bytes are resident either way and were
	// already counted against MaxRequestBodyBytes above.
	//
	// Ownership: GetBody deliberately hands out NON-owning readers. The spool
	// file is deleted by admittedFileBody.Close(), and a proxy attempt closes
	// whatever it is given — so if a replay handed out an owning body, the
	// first attempt's Close would delete the file out from under the second.
	// The retry loop (retryingProxy) therefore keeps the owning body and
	// closes it exactly once; every attempt, including the first, proxies a
	// NopCloser. When retry is disabled nothing calls GetBody and r.Body stays
	// the owning body, which is byte-identical to the pre-ADR-201 path.
	if total == 0 {
		// An empty body (an empty chunked upload) is no body: the forwarder
		// then sends none instead of pumping an empty stream.
		r.Body = http.NoBody
		r.GetBody = func() (io.ReadCloser, error) { return http.NoBody, nil }
	} else if spool != nil {
		if _, err := spool.Seek(0, io.SeekStart); err != nil {
			cleanupSpool()
			api.WriteProblem(w, api.ErrInternal("request body admission storage is unavailable"))
			return true
		}
		r.Body = &admittedFileBody{File: spool, path: spool.Name(), lease: lease}
		r.GetBody = func() (io.ReadCloser, error) {
			if _, err := spool.Seek(0, io.SeekStart); err != nil {
				return nil, err
			}
			return io.NopCloser(spool), nil
		}
	} else {
		body := append([]byte(nil), memory.Bytes()...)
		r.Body = io.NopCloser(bytes.NewReader(body))
		r.GetBody = func() (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(body)), nil
		}
	}
	r.ContentLength = total
	r.TransferEncoding = nil
	return false
}
