package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/workspacearchive"
)

type sandboxSourcePreparationError struct{ error }

func (e sandboxSourcePreparationError) Unwrap() error { return e.error }

func submitSandboxJobWithLocalSource(ctx context.Context, client *Client, directory, key string, request api.CreateSandboxJobRequest, recoverSubmission bool) (api.SandboxJob, error) {
	file, err := os.CreateTemp("", "gregale-sandbox-source-*")
	if err != nil {
		return api.SandboxJob{}, sandboxSourcePreparationError{err}
	}
	defer func() { _ = os.Remove(file.Name()) }()
	defer func() { _ = file.Close() }()

	hash := sha256.New()
	size, _, err := writeSandboxJobSource(ctx, io.MultiWriter(file, hash), directory)
	if err != nil {
		return api.SandboxJob{}, sandboxSourcePreparationError{err}
	}
	digest := hex.EncodeToString(hash.Sum(nil))
	replay := api.SandboxJobLocalSourceReplayRequest{
		CreateSandboxJobRequest: request, SourceBytes: size, SourceSHA256: digest,
	}
	recover := func() (api.SandboxJob, bool, error) {
		job, found, err := client.RecoverSandboxJobFromLocalSource(ctx, key, replay)
		if !found {
			return job, false, err
		}
		if job.SourceSnapshot == nil {
			return api.SandboxJob{}, false, errors.New("the recovered job did not include a source snapshot")
		}
		if err := verifySandboxJobSource(*job.SourceSnapshot, size, digest); err != nil {
			return api.SandboxJob{}, false, err
		}
		return job, true, nil
	}
	if recoverSubmission {
		if job, found, err := recover(); found || err != nil {
			return job, err
		}
	}
	upload := func() (api.SandboxSnapshot, error) {
		if _, err := file.Seek(0, io.SeekStart); err != nil {
			return api.SandboxSnapshot{}, err
		}
		return client.UploadSandboxSource(ctx, file, size, digest)
	}

	snapshot, reused, err := client.LookupSandboxSource(ctx, size, digest)
	if err == nil && !reused {
		snapshot, err = upload()
	}
	if err != nil {
		return api.SandboxJob{}, sandboxSourcePreparationError{err}
	}
	if err := verifySandboxJobSource(snapshot, size, digest); err != nil {
		return api.SandboxJob{}, sandboxSourcePreparationError{err}
	}
	request.SnapshotID = snapshot.ID
	job, err := client.CreateSandboxJob(ctx, key, request)

	var problem *api.APIError
	if reused && errors.As(err, &problem) && problem.Problem.Status == http.StatusNotFound &&
		problem.Problem.Code == api.CodeSandboxSnapshotNotFound {
		// The server rejected the source before admitting the job. Upload the
		// same staged bytes and retry once with the same submission key.
		snapshot, err = upload()
		if err != nil {
			return api.SandboxJob{}, sandboxSourcePreparationError{err}
		}
		if err := verifySandboxJobSource(snapshot, size, digest); err != nil {
			return api.SandboxJob{}, sandboxSourcePreparationError{err}
		}
		reused = false
		request.SnapshotID = snapshot.ID
		job, err = client.CreateSandboxJob(ctx, key, request)
	}
	if recoverSubmission && errors.As(err, &problem) && problem.Problem.Code == api.CodeIdempotencyKeyReused {
		// Admission can finish after the initial recovery request.
		if recovered, found, recoverErr := recover(); found || recoverErr != nil {
			return recovered, recoverErr
		}
	}
	if reused {
		_, _ = fmt.Fprintf(osStderr, "Reusing source snapshot %s\n", snapshot.ID)
	} else {
		_, _ = fmt.Fprintf(osStderr, "Source snapshot %s\n", snapshot.ID)
	}
	return job, err
}

func writeSandboxJobSource(ctx context.Context, dst io.Writer, directory string) (compressedBytes, unpackedBytes int64, err error) {
	limit := sandboxTransferMaxBytes()
	writer := &sandboxArchiveWriter{ctx: ctx, w: dst, left: limit}
	unpackedBytes, err = workspacearchive.CreateSourceWithSize(ctx, writer, directory, limit, api.SandboxArchiveEntriesMax)
	if err != nil {
		return 0, 0, err
	}
	return limit - writer.left, unpackedBytes, nil
}

func verifySandboxJobSource(snapshot api.SandboxSnapshot, size int64, digest string) error {
	if uuid.Validate(snapshot.ID) != nil || snapshot.State != "ready" || snapshot.Bytes != size || snapshot.SHA256 != digest {
		return errors.New("the source snapshot receipt did not match the local archive")
	}
	return nil
}
