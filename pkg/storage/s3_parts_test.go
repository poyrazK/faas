package storage

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Parts of one upload go several at once, come back in number order with
// every byte, and never more than the process-wide extra slots plus the
// upload's own.
func TestUploadPartsSendsPartsConcurrently(t *testing.T) {
	const partCount = 9
	body := make([]byte, (partCount-1)*s3PartSize+12345)
	if _, err := rand.Read(body); err != nil {
		t.Fatal(err)
	}
	var (
		mu       sync.Mutex
		got      = map[int32][]byte{}
		inFlight atomic.Int32
		peak     atomic.Int32
	)
	upload := func(_ context.Context, number int32, data []byte) (string, error) {
		n := inFlight.Add(1)
		defer inFlight.Add(-1)
		for {
			p := peak.Load()
			if n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
		mu.Lock()
		got[number] = bytes.Clone(data)
		mu.Unlock()
		return fmt.Sprintf("etag-%d", number), nil
	}
	r := bytes.NewReader(body)
	first := make([]byte, s3PartSize)
	n, err := readPart(context.Background(), r, first)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	parts, err := uploadParts(context.Background(), r, first, n, upload)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%d parts of 20 ms each in %s, peak %d at once", partCount, time.Since(start).Round(time.Millisecond), peak.Load())
	if len(parts) != partCount {
		t.Fatalf("%d parts, want %d", len(parts), partCount)
	}
	var joined []byte
	for i, p := range parts {
		if p.number != int32(i+1) || p.etag != fmt.Sprintf("etag-%d", i+1) {
			t.Fatalf("part %d = %+v, want number %d in order", i, p, i+1)
		}
		joined = append(joined, got[p.number]...)
	}
	if !bytes.Equal(joined, body) {
		t.Fatal("the uploaded parts do not join to the body")
	}
	if p := peak.Load(); p < 2 || p > s3ExtraPartUploads+1 {
		t.Fatalf("peak %d parts at once, want 2..%d", p, s3ExtraPartUploads+1)
	}
	if len(s3ExtraPartSlots) != 0 {
		t.Fatalf("%d extra slots still held after the upload", len(s3ExtraPartSlots))
	}
}

// One failed part fails the upload with that part's error and leaves no
// borrowed slot behind.
func TestUploadPartsStopsOnAFailedPart(t *testing.T) {
	boom := errors.New("part refused")
	body := bytes.NewReader(make([]byte, 5*s3PartSize))
	first := make([]byte, s3PartSize)
	n, err := readPart(context.Background(), body, first)
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	_, err = uploadParts(context.Background(), body, first, n, func(ctx context.Context, number int32, _ []byte) (string, error) {
		calls.Add(1)
		if number == 2 {
			return "", boom
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(50 * time.Millisecond):
			return "ok", nil
		}
	})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want the failed part's error", err)
	}
	if len(s3ExtraPartSlots) != 0 {
		t.Fatalf("%d extra slots still held after the failure", len(s3ExtraPartSlots))
	}
}
