package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"os"
	"os/exec"
	"testing"
	"testing/synctest"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestBucketDownloadCheckpointBatch(t *testing.T) {
	const workers = 16
	failed := errors.New("checkpoint failed")
	for _, tc := range []struct {
		name              string
		syncErr, writeErr error
	}{
		{name: "all workers share one commit"},
		{name: "data sync fails", syncErr: failed},
		{name: "checkpoint write fails", writeErr: failed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				old := bucketDownloadPartPrefix{Size: bucketDownloadCheckpointInterval, SHA256: "previous"}
				prefix := bucketDownloadPartPrefix{Size: 2 * bucketDownloadCheckpointInterval, SHA256: "updated"}
				var syncs, writes int
				writing, finishWrite := make(chan struct{}), make(chan struct{})
				checkpoint := &bucketDownloadCheckpointWriter{
					batchSize: workers, batchWindow: bucketDownloadCheckpointBatchWindow,
					parts: map[int32]bucketDownloadPartPrefix{1: old},
					syncData: func() error {
						syncs++
						return tc.syncErr
					},
					writeParts: func(parts map[int32]bucketDownloadPartPrefix) error {
						writes++
						if syncs != 1 || len(parts) != workers {
							t.Error("checkpoint write did not follow one data sync for the group", len(parts), syncs)
						}
						for number := int32(1); number <= workers; number++ {
							if parts[number] != prefix {
								t.Error("checkpoint omitted the updated prefix for part", number)
							}
						}
						if writes == 1 {
							close(writing)
						}
						<-finishWrite
						return tc.writeErr
					},
				}
				started := time.Now()
				deadline := time.NewTimer(time.Second)
				defer deadline.Stop()
				results := make(chan error, workers)
				start := make(chan struct{})
				for number := int32(1); number <= workers; number++ {
					go func() {
						<-start
						results <- checkpoint.save(number, prefix)
					}()
				}
				close(start)
				if tc.syncErr == nil {
					select {
					case <-writing:
					case <-deadline.C:
						close(finishWrite)
						t.Fatal("the full batch did not start a checkpoint write")
					}
					synctest.Wait()
					select {
					case err := <-results:
						close(finishWrite)
						t.Fatal("worker returned before its batch was durable", err)
					default:
					}
				}
				close(finishWrite)
				wantErr := tc.syncErr
				if wantErr == nil {
					wantErr = tc.writeErr
				}
				for range workers {
					select {
					case err := <-results:
						if !errors.Is(err, wantErr) {
							t.Fatal("unexpected worker result", err, wantErr)
						}
					case <-deadline.C:
						t.Fatal("the full batch did not release its workers")
					}
				}
				wantWrites := 1
				if tc.syncErr != nil {
					wantWrites = 0
				}
				if syncs != 1 || writes != wantWrites || time.Since(started) != 0 {
					t.Fatal("unexpected checkpoint operations or wait", syncs, writes, time.Since(started))
				}
				if wantErr != nil {
					if len(checkpoint.parts) != 1 || checkpoint.parts[1] != old {
						t.Fatal("failed batch changed the committed checkpoint", checkpoint.parts)
					}
				} else if len(checkpoint.parts) != workers || checkpoint.parts[1] != prefix {
					t.Fatal("successful batch did not advance the committed checkpoint", checkpoint.parts)
				}
			})
		})
	}
}

func TestBucketDownloadCheckpointFlushesWithoutFullBatch(t *testing.T) {
	for _, workers := range []int{1, 16} {
		synctest.Test(t, func(t *testing.T) {
			checkpoint := &bucketDownloadCheckpointWriter{
				batchSize: workers, batchWindow: bucketDownloadCheckpointBatchWindow,
				parts:    make(map[int32]bucketDownloadPartPrefix),
				syncData: func() error { return nil },
				writeParts: func(parts map[int32]bucketDownloadPartPrefix) error {
					if len(parts) != 1 || parts[1].Size != bucketDownloadCheckpointInterval {
						t.Error("unexpected sparse checkpoint", parts)
					}
					return nil
				},
			}
			started := time.Now()
			if err := checkpoint.save(1, bucketDownloadPartPrefix{Size: bucketDownloadCheckpointInterval}); err != nil {
				t.Fatal(err)
			}
			wantDelay := bucketDownloadCheckpointBatchWindow
			if workers == 1 {
				wantDelay = 0
			}
			if elapsed := time.Since(started); elapsed != wantDelay {
				t.Fatal("unexpected wait for a lone worker", workers, elapsed)
			}
		})
	}
}

const (
	checkpointBatchTestWorkers  = 16
	checkpointBatchTestPartSize = 3 * bucketDownloadCheckpointInterval
)

func TestBucketDownloadCheckpointBatchAfterKill(t *testing.T) {
	previous := bucketDownloadZeroPrefix(t, bucketDownloadCheckpointInterval)
	newPrefix := bucketDownloadZeroPrefix(t, 2*bucketDownloadCheckpointInterval)
	for _, phase := range []string{"before commit", "after commit"} {
		t.Run(phase, func(t *testing.T) {
			dir := t.TempDir()
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = root.Close() }()
			data, err := openBucketDownloadStateFile(root, downloadCheckpointData, os.O_RDWR|os.O_CREATE|os.O_EXCL)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = data.Close() }()
			if err := data.Truncate(checkpointBatchTestPartSize * checkpointBatchTestWorkers); err != nil {
				t.Fatal(err)
			}
			checkpoint, err := openBucketDownloadPartialCheckpoint(root, data, 1)
			if err != nil {
				t.Fatal(err)
			}
			if err := checkpoint.save(1, previous); err != nil {
				t.Fatal(err)
			}

			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestBucketDownloadCheckpointBatchProcess$")
			cmd.Env = append(os.Environ(), "GREGALE_TEST_CHECKPOINT_BATCH="+phase, "GREGALE_TEST_CHECKPOINT_DIR="+dir)
			var output bytes.Buffer
			cmd.Stdout, cmd.Stderr = &output, &output
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			stopped := make(chan struct{})
			go func() {
				_ = cmd.Wait()
				close(stopped)
			}()
			defer func() {
				_ = cmd.Process.Kill()
				<-stopped
			}()
			ticker := time.NewTicker(10 * time.Millisecond)
			defer ticker.Stop()
			for {
				if _, err := root.Stat("test-ready"); err == nil {
					break
				}
				select {
				case <-ticker.C:
				case <-stopped:
					t.Fatalf("CLI stopped before reaching the commit boundary:\n%s", &output)
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			}
			if err := cmd.Process.Kill(); err != nil {
				t.Fatal(err)
			}
			<-stopped

			checkpoint, err = openBucketDownloadPartialCheckpoint(root, data, checkpointBatchTestWorkers)
			if err != nil {
				t.Fatal(err)
			}
			want := bucketDownloadPartPrefix{}
			for number := int32(1); number <= checkpointBatchTestWorkers; number++ {
				switch {
				case phase == "after commit":
					want = newPrefix
				case number == 1:
					want = previous
				default:
					want = bucketDownloadPartPrefix{}
				}
				part := api.ObjectMultipartDownloadPart{PartNumber: number, SizeBytes: checkpointBatchTestPartSize}
				if got := checkpoint.prefix(part); got != want {
					t.Fatal("restart read the wrong checkpoint for part", number, got, want)
				}
			}
			part := api.ObjectMultipartDownloadPart{PartNumber: 1, SizeBytes: checkpointBatchTestPartSize}
			progress := bucketPartDownloadProgress{digest: sha256.New(), checkpoint: checkpoint}
			if err := progress.restorePrefix(ctx, data, bucketDownloadWorkPart{part: part, prefix: checkpoint.prefix(part)}); err != nil {
				t.Fatal(err)
			}
			wantSize := previous.Size
			if phase == "after commit" {
				wantSize = newPrefix.Size
			}
			if progress.received != wantSize {
				t.Fatal("recovery could not verify the durable prefix", progress.received, wantSize)
			}
		})
	}
}

func TestBucketDownloadCheckpointBatchProcess(t *testing.T) {
	phase := os.Getenv("GREGALE_TEST_CHECKPOINT_BATCH")
	if phase == "" {
		return
	}
	root, err := os.OpenRoot(os.Getenv("GREGALE_TEST_CHECKPOINT_DIR"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	data, err := openBucketDownloadStateFile(root, downloadCheckpointData, os.O_RDWR)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = data.Close() }()
	checkpoint, err := openBucketDownloadPartialCheckpoint(root, data, checkpointBatchTestWorkers)
	if err != nil {
		t.Fatal(err)
	}
	checkpoint.batchWindow = time.Minute
	write := checkpoint.writeParts
	checkpoint.writeParts = func(parts map[int32]bucketDownloadPartPrefix) error {
		if len(parts) != checkpointBatchTestWorkers {
			return errors.New("workers were split across checkpoint commits")
		}
		if phase == "after commit" {
			if err := write(parts); err != nil {
				return err
			}
		}
		if err := root.WriteFile("test-ready", nil, 0600); err != nil {
			return err
		}
		time.Sleep(time.Minute)
		return errors.New("test process was not killed")
	}
	prefix := bucketDownloadZeroPrefix(t, 2*bucketDownloadCheckpointInterval)
	results := make(chan error, checkpointBatchTestWorkers)
	for number := int32(1); number <= checkpointBatchTestWorkers; number++ {
		go func() { results <- checkpoint.save(number, prefix) }()
	}
	t.Fatal(<-results)
}

func bucketDownloadZeroPrefix(t *testing.T, size int64) bucketDownloadPartPrefix {
	t.Helper()
	digest := sha256.New()
	if _, err := writeBucketDownloadTestBytes(digest, size, 0); err != nil {
		t.Fatal(err)
	}
	return bucketDownloadPartPrefix{Size: size, SHA256: base64.StdEncoding.EncodeToString(digest.Sum(nil))}
}
