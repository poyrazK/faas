package objectnode

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"
)

func TestUploadPartIndexedCapacityReadsOnlySelectedPart(t *testing.T) {
	s := testStore(t)
	u, err := s.CreateMultipart("test-bucket", "key", MultipartOptions{MaxBytes: 34})
	if err != nil {
		t.Fatal(err)
	}
	original := multipartPart(t, s, u, 1, []byte("aa"))
	for number := int32(2); number <= 33; number++ {
		multipartPart(t, s, u, number, []byte("x"))
	}
	for number := int32(2); number <= 33; number++ {
		// A directory scan cannot decode any of the other part records.
		path := filepath.Join(s.partPath(u.ID, number), "current.json")
		if err := os.WriteFile(path, []byte("invalid fixture record"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.UploadPart(t.Context(), u.Bucket, u.Key, u.ID, 1, strings.NewReader("aaa"), 3, PutOptions{}); !errors.Is(err, ErrCapacity) {
		t.Fatal("replacement exceeded the indexed capacity", err)
	}
	replacement := multipartPart(t, s, u, 1, []byte("b"))
	if replacement.Object.ID == original.Object.ID {
		t.Fatal("replacement reused the old data identity", replacement)
	}
	oldFile := filepath.Join(s.partPath(u.ID, 1), original.Object.ID+".data")
	if _, err := os.Stat(oldFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("replacement retained its previous blob", err)
	}
	multipartPart(t, s, u, 34, []byte("x"))
	if status, err := s.CatalogIndexStatus(); err != nil || !status.Ready {
		t.Fatal("valid indexed capacity did not stay ready", status, err)
	}
}

func TestUploadPartIndexedCapacityFallsBackToDurableParts(t *testing.T) {
	for _, mode := range []string{"stale total", "stale part", "unavailable"} {
		t.Run(mode, func(t *testing.T) {
			s := testStore(t)
			u, err := s.CreateMultipart("test-bucket", "key", MultipartOptions{MaxBytes: 8})
			if err != nil {
				t.Fatal(err)
			}
			first := multipartPart(t, s, u, 1, []byte("aa"))
			multipartPart(t, s, u, 2, []byte("bbbbbb"))
			if mode == "unavailable" {
				s.mu.Lock()
				s.failCatalogIndex()
				s.mu.Unlock()
			} else if err := s.catalogIndex.db.Update(func(tx *bolt.Tx) error {
				if mode == "stale part" {
					parts := tx.Bucket([]byte(usagePartsBucket))
					stale := slices.Clone(parts.Get([]byte(u.ID + ":" + fmtSequence(2))))
					return parts.Put([]byte(u.ID+":"+fmtSequence(1)), stale)
				}
				up, exists, err := readUsageUpload(tx, u.ID)
				if err != nil || !exists {
					return ErrCatalogIndex
				}
				up.Bytes--
				body, err := json.Marshal(sealUsageUpload(up))
				if err != nil {
					return err
				}
				return tx.Bucket([]byte(usageUploadsBucket)).Put([]byte(u.ID), body)
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := s.UploadPart(t.Context(), u.Bucket, u.Key, u.ID, 1, strings.NewReader("ccc"), 3, PutOptions{}); !errors.Is(err, ErrCapacity) {
				t.Fatal("the index fault permitted an oversized replacement", err)
			}
			current, err := s.readPart(u.ID, 1)
			if err != nil || current.Object.ID != first.Object.ID {
				t.Fatal("the rejected replacement changed the selected part", current, err)
			}
			multipartPart(t, s, u, 2, []byte("bbbb"))
			multipartPart(t, s, u, 3, []byte("cc"))
			if status, err := s.CatalogIndexStatus(); err != nil || status.Ready || status.Failures != 1 {
				t.Fatal("untrusted index was not disabled", status, err)
			}
		})
	}
}

func TestUploadPartIndexedCapacitySerializesConcurrentWrites(t *testing.T) {
	s := testStore(t)
	u, err := s.CreateMultipart("test-bucket", "key", MultipartOptions{MaxBytes: 7})
	if err != nil {
		t.Fatal(err)
	}
	multipartPart(t, s, u, 1, []byte("aaa"))
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	resume := make(chan struct{})
	defer func() {
		select {
		case <-resume:
		default:
			close(resume)
		}
	}()
	results := make(chan error, 2)
	for _, number := range []int32{2, 3} {
		entered := make(chan struct{})
		body := &handoffWaitReader{entered: entered, resume: resume, body: strings.NewReader("part")}
		go func() {
			_, err := s.UploadPart(ctx, u.Bucket, u.Key, u.ID, number, body, 4, PutOptions{})
			results <- err
		}()
		select {
		case <-entered:
		case <-ctx.Done():
			t.Fatal("part upload did not begin streaming", ctx.Err())
		}
	}
	close(resume)
	var accepted, rejected int
	for range 2 {
		select {
		case err := <-results:
			switch {
			case err == nil:
				accepted++
			case errors.Is(err, ErrCapacity):
				rejected++
			default:
				t.Fatal(err)
			}
		case <-ctx.Done():
			t.Fatal("part upload did not finish", ctx.Err())
		}
	}
	parts, truncated, err := s.ListParts(u.Bucket, u.Key, u.ID, 0, 10)
	if err != nil || accepted != 1 || rejected != 1 || truncated || len(parts) != 2 ||
		parts[0].Object.Size+parts[1].Object.Size != u.MaxBytes {
		t.Fatal("concurrent writes exceeded the capacity", accepted, rejected, parts, err)
	}
}
