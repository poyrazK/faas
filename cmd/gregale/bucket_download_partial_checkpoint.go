package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectchecksum"
)

const (
	bucketDownloadCheckpointInterval    = 64 << 20
	bucketDownloadCheckpointBatchWindow = 10 * time.Millisecond
)

type bucketDownloadPartPrefix struct {
	Size   int64  `json:"size_bytes"`
	SHA256 string `json:"sha256"`
}

func (p bucketDownloadPartPrefix) valid(partSize int64) bool {
	return p.Size > 0 && p.Size < partSize && p.Size%bucketDownloadCheckpointInterval == 0 &&
		objectchecksum.ValidPart("SHA256", p.SHA256)
}

type bucketDownloadCheckpointWriter struct {
	syncData       func() error
	writeParts     func(map[int32]bucketDownloadPartPrefix) error
	writeCompleted func([]int32) error
	writeState     func([]int32, map[int32]bucketDownloadPartPrefix) error
	keepLastPrefix bool
	batchSize      int
	batchWindow    time.Duration

	mu    sync.Mutex
	parts map[int32]bucketDownloadPartPrefix
	batch *bucketDownloadCheckpointBatch
}

type bucketDownloadCheckpointUpdate struct {
	prefix   bucketDownloadPartPrefix
	complete bool
}

type bucketDownloadCheckpointBatch struct {
	updates map[int32]bucketDownloadCheckpointUpdate
	full    chan struct{}
	done    chan struct{}
	err     error
}

func newBucketDownloadCheckpointWriter(data interface{ Sync() error }, workers int) *bucketDownloadCheckpointWriter {
	return &bucketDownloadCheckpointWriter{
		syncData:  data.Sync,
		batchSize: workers, batchWindow: bucketDownloadCheckpointBatchWindow,
		parts: make(map[int32]bucketDownloadPartPrefix),
	}
}

func openBucketDownloadPartialCheckpoint(root *os.Root, data *os.File, workers int) (*bucketDownloadCheckpointWriter, error) {
	// A prior run can stop before replacing the last committed checkpoint.
	if err := root.Remove(downloadCheckpointPartialTemp); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	checkpoint := newBucketDownloadCheckpointWriter(data, workers)
	checkpoint.writeParts = func(parts map[int32]bucketDownloadPartPrefix) error {
		return writeBucketDownloadState(root, downloadCheckpointPartialTemp, downloadCheckpointPartial, parts)
	}
	file, err := openBucketDownloadStateFile(root, downloadCheckpointPartial, os.O_RDONLY)
	if errors.Is(err, os.ErrNotExist) {
		return checkpoint, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if err := checkBucketDownloadLinkCount(info); err != nil {
		return nil, err
	}
	if info.Size() <= api.MaxObjectMultipartCheckpointBytes {
		var saved map[int32]bucketDownloadPartPrefix
		decoder := json.NewDecoder(io.LimitReader(file, api.MaxObjectMultipartCheckpointBytes+1))
		if decoder.Decode(&saved) == nil && errors.Is(decoder.Decode(new(any)), io.EOF) &&
			saved != nil && len(saved) <= api.MaxMultipartParts {
			for number := range saved {
				if number < 1 || number > api.MaxMultipartParts {
					delete(saved, number)
				}
			}
			checkpoint.parts = saved
		}
	}
	return checkpoint, nil
}

// prefix is called before download workers start updating the checkpoint.
func (c *bucketDownloadCheckpointWriter) prefix(part api.ObjectMultipartDownloadPart) bucketDownloadPartPrefix {
	if c != nil {
		prefix := c.parts[part.PartNumber]
		if prefix.valid(part.SizeBytes) {
			return prefix
		}
	}
	return bucketDownloadPartPrefix{}
}

func (c *bucketDownloadCheckpointWriter) save(number int32, prefix bucketDownloadPartPrefix) error {
	return c.enqueue(number, bucketDownloadCheckpointUpdate{prefix: prefix})
}

func (c *bucketDownloadCheckpointWriter) complete(number int32) error {
	return c.enqueue(number, bucketDownloadCheckpointUpdate{complete: true})
}

func (c *bucketDownloadCheckpointWriter) enqueue(number int32, update bucketDownloadCheckpointUpdate) error {
	c.mu.Lock()
	batch := c.batch
	leader := batch == nil
	if leader {
		batch = &bucketDownloadCheckpointBatch{
			updates: make(map[int32]bucketDownloadCheckpointUpdate),
			full:    make(chan struct{}),
			done:    make(chan struct{}),
		}
		c.batch = batch
	}
	size := len(batch.updates)
	batch.updates[number] = update
	if size < c.batchSize && len(batch.updates) == c.batchSize {
		close(batch.full)
	}
	c.mu.Unlock()

	// The first worker flushes the group. Every worker waits for the same
	// result before advancing beyond its current checkpoint boundary.
	if !leader {
		<-batch.done
		return batch.err
	}
	if c.batchSize > 1 {
		timer := time.NewTimer(c.batchWindow)
		defer timer.Stop()
		select {
		case <-batch.full:
		case <-timer.C:
		}
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	c.batch = nil
	batch.err = c.commit(batch.updates)
	close(batch.done)
	return batch.err
}

// commit is called with mu held. Completion markers only refer to synced
// bytes. Once those markers are recorded, the saved prefixes can be removed.
func (c *bucketDownloadCheckpointWriter) commit(updates map[int32]bucketDownloadCheckpointUpdate) error {
	if err := c.syncData(); err != nil {
		return err
	}
	var completed []int32
	var changed bool
	next := maps.Clone(c.parts)
	for number, update := range updates {
		if update.complete {
			completed = append(completed, number)
			if _, ok := next[number]; ok {
				delete(next, number)
				changed = true
			}
		} else {
			if c.keepLastPrefix {
				clear(next)
			}
			next[number] = update.prefix
			changed = true
		}
	}
	if c.writeState != nil {
		return c.persist(completed, next)
	}
	if len(completed) != 0 {
		if err := c.writeCompleted(completed); err != nil {
			return err
		}
	}
	if changed {
		return c.persist(nil, next)
	}
	return nil
}

func (c *bucketDownloadCheckpointWriter) forget(number int32) error {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.parts[number]; !ok {
		return nil
	}
	next := maps.Clone(c.parts)
	delete(next, number)
	return c.persist(nil, next)
}

// persist is called with mu held, after any newly recorded data is synced.
func (c *bucketDownloadCheckpointWriter) persist(completed []int32, next map[int32]bucketDownloadPartPrefix) error {
	var err error
	if c.writeState != nil {
		err = c.writeState(completed, next)
	} else {
		err = c.writeParts(next)
	}
	if err != nil {
		return err
	}
	c.parts = next
	return nil
}

func (p *bucketPartDownloadProgress) restorePrefix(ctx context.Context, file io.ReaderAt, work bucketDownloadWorkPart) error {
	prefix := work.prefix
	if prefix.Size == 0 {
		return nil
	}
	reader := bucketContextReader{ctx, io.NewSectionReader(file, work.offset, prefix.Size)}
	n, err := io.Copy(p.digest, reader)
	if err != nil {
		return fmt.Errorf("verify saved prefix: %w", err)
	}
	if n != prefix.Size || base64.StdEncoding.EncodeToString(p.digest.Sum(nil)) != prefix.SHA256 {
		p.reset()
		return p.checkpoint.forget(work.part.PartNumber)
	}
	p.received = n
	return nil
}
