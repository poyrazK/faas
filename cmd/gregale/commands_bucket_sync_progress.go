package main

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"math"
	"slices"
	"strings"
	"sync"
	"time"
)

type bucketSyncProgressEvent struct {
	Type           string         `json:"type"`
	SchemaVersion  int            `json:"schema_version"`
	Event          string         `json:"event"`
	TotalFiles     int            `json:"total_files"`
	Files          map[string]int `json:"files"`
	TotalBytes     int64          `json:"total_bytes"`
	ConfirmedBytes int64          `json:"confirmed_bytes"`
	CommittedBytes int64          `json:"committed_bytes"`
	ElapsedMS      int64          `json:"elapsed_ms"`
}

type bucketSyncProgress struct {
	mu       sync.Mutex
	event    bucketSyncProgressEvent
	revision uint64

	mode    listExportProgressMode
	writer  io.Writer
	started time.Time
	stop    chan string
	done    chan struct{}
}

type bucketSyncFileProgress struct {
	run       *bucketSyncProgress
	phase     string
	size      int64
	confirmed int64
}

func newBucketSyncProgress(w io.Writer, mode listExportProgressMode, entries []bucketSyncEntry) *bucketSyncProgress {
	if mode == listExportProgressOff {
		return nil
	}
	p := &bucketSyncProgress{
		mode: mode, writer: w, stop: make(chan string, 1), done: make(chan struct{}),
		event: bucketSyncProgressEvent{
			Type: "bucket_sync_progress", SchemaVersion: 1, TotalFiles: len(entries), Files: make(map[string]int),
		},
	}
	for _, entry := range entries {
		if size, transfer := entry.transferSize(); transfer {
			p.event.Files["queued"]++
			p.event.TotalBytes = addSyncProgressBytes(p.event.TotalBytes, size)
		} else {
			p.event.Files["skipped"]++
		}
	}
	return p
}

func (p *bucketSyncProgress) start() {
	if p == nil {
		return
	}
	p.started = time.Now()
	initial, _ := p.snapshot("start")
	go p.render(initial)
}

func (p *bucketSyncProgress) finish(event string) {
	if p == nil {
		return
	}
	p.stop <- event
	timer := time.NewTimer(listExportProgressInterval)
	defer timer.Stop()
	select {
	case <-p.done:
	case <-timer.C:
		// Bound how long a slow progress consumer can delay the final report.
	}
}

func (p *bucketSyncProgress) render(initial bucketSyncProgressEvent) {
	defer close(p.done)
	if !p.write(initial) {
		return
	}
	ticker := time.NewTicker(listExportProgressInterval)
	defer ticker.Stop()
	var lastRevision uint64
	for {
		select {
		case event := <-p.stop:
			final, _ := p.snapshot(event)
			p.write(final)
			return
		case <-ticker.C:
			update, revision := p.snapshot("update")
			if revision != lastRevision {
				if !p.write(update) {
					return
				}
				lastRevision = revision
			}
		}
	}
}

func (p *bucketSyncProgress) snapshot(kind string) (bucketSyncProgressEvent, uint64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	event := p.event
	event.Files = maps.Clone(p.event.Files)
	event.Event, event.ElapsedMS = kind, time.Since(p.started).Milliseconds()
	return event, p.revision
}

func (p *bucketSyncProgress) write(event bucketSyncProgressEvent) bool {
	var data []byte
	if p.mode == listExportProgressNDJSON {
		encoded, err := json.Marshal(event)
		if err != nil {
			return false
		}
		data = append(encoded, '\n')
	} else {
		var files []string
		for _, phase := range slices.Sorted(maps.Keys(event.Files)) {
			files = append(files, fmt.Sprintf("%s=%d", strings.ReplaceAll(phase, "_", " "), event.Files[phase]))
		}
		data = fmt.Appendf(nil, "Sync %s | files %d [%s] | confirmed %d/%d bytes | committed %d bytes | elapsed %dms\n",
			event.Event, event.TotalFiles, strings.Join(files, ", "), event.ConfirmedBytes, event.TotalBytes, event.CommittedBytes, event.ElapsedMS)
	}
	n, err := p.writer.Write(data)
	return err == nil && n == len(data)
}

func (p *bucketSyncFileProgress) multipart(confirmed int64, committing bool) {
	if committing {
		p.update("committing", confirmed)
		return
	}
	p.update("uploading", confirmed)
}

func (p *bucketSyncFileProgress) update(phase string, confirmed int64) {
	if p.run == nil {
		return
	}
	run := p.run
	run.mu.Lock()
	defer run.mu.Unlock()
	if (phase == "completed" || phase == bucketSyncCandidateStaged) && p.phase != phase {
		confirmed = p.size
		run.event.CommittedBytes = addSyncProgressBytes(run.event.CommittedBytes, p.size)
	}
	confirmed = max(p.confirmed, min(confirmed, p.size))
	if phase == p.phase && confirmed == p.confirmed {
		return
	}
	if phase != p.phase {
		run.event.Files[p.phase]--
		if run.event.Files[p.phase] == 0 {
			delete(run.event.Files, p.phase)
		}
		run.event.Files[phase]++
		p.phase = phase
	}
	run.event.ConfirmedBytes = addSyncProgressBytes(run.event.ConfirmedBytes, confirmed-p.confirmed)
	p.confirmed = confirmed
	run.revision++
}

func addSyncProgressBytes(total, delta int64) int64 {
	return total + min(delta, math.MaxInt64-total)
}
