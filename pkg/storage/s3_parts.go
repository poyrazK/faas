package storage

import (
	"context"
	"errors"
	"io"
	"slices"
	"sync"
)

// s3ExtraPartUploads is how many parts, beyond the one every multipart
// upload sends itself, this process uploads at the same time, over all its
// uploads. Parts went one at a time: a sandbox pause capture's memory image
// took 24-68 s to reach the store on a production node (2026-12-20), most of
// it one connection's throughput. Each borrowed slot holds one more part
// buffer (s3PartSize), so the process holds at most 3 x 16 MiB more than
// before, whatever number of uploads run; builderd's 512 MiB limit is the
// reason it is not larger. An upload that finds no free slot sends its part
// itself, as before.
const s3ExtraPartUploads = 3

var (
	s3ExtraPartSlots = make(chan struct{}, s3ExtraPartUploads)
	s3PartBuffers    = sync.Pool{New: func() any { b := make([]byte, s3PartSize); return &b }}
)

// uploadedPart is one part's number and the ETag the store answered.
type uploadedPart struct {
	number int32
	etag   string
}

// uploadParts reads body in s3PartSize parts and hands each to upload, the
// first being first[:n], which the caller already read. It returns the parts
// in number order. Parts are read in order by the calling goroutine; a part
// is uploaded by a borrowed goroutine when a slot is free and by the caller
// otherwise, so the upload never waits for a slot. The first failure cancels
// the rest; the caller aborts the upload.
func uploadParts(ctx context.Context, body io.Reader, first []byte, n int, upload func(ctx context.Context, number int32, data []byte) (string, error)) ([]uploadedPart, error) {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	var (
		mu    sync.Mutex
		parts []uploadedPart
		wg    sync.WaitGroup
	)
	send := func(number int32, data []byte) error {
		etag, err := upload(ctx, number, data)
		if err != nil {
			cancel(err)
			return err
		}
		mu.Lock()
		parts = append(parts, uploadedPart{number: number, etag: etag})
		mu.Unlock()
		return nil
	}
	finish := func(err error) ([]uploadedPart, error) {
		if err != nil {
			cancel(err)
		}
		wg.Wait()
		if cause := context.Cause(ctx); cause != nil {
			return nil, cause
		}
		slices.SortFunc(parts, func(a, b uploadedPart) int { return int(a.number - b.number) })
		return parts, nil
	}
	buf := first
	for number := int32(1); ; number++ {
		if number > s3MaxParts {
			return finish(errS3TooManyParts)
		}
		select {
		case s3ExtraPartSlots <- struct{}{}:
			// The borrowed goroutine keeps this buffer; the next part is
			// read into another.
			data, next := buf[:n], s3PartBuffers.Get().(*[]byte)
			owned := buf
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer func() { <-s3ExtraPartSlots }()
				_ = send(number, data)
				if cap(owned) == s3PartSize {
					owned = owned[:s3PartSize]
					s3PartBuffers.Put(&owned)
				}
			}()
			buf = *next
		default:
			if err := send(number, buf[:n]); err != nil {
				return finish(err)
			}
		}
		var err error
		n, err = readPart(ctx, body, buf)
		if errors.Is(err, io.EOF) && n == 0 {
			return finish(nil)
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return finish(err)
		}
		// A short final read (io.EOF with n > 0) is uploaded by the next
		// iteration, which then observes EOF with n == 0 and completes.
	}
}

var errS3TooManyParts = errors.New("artifact exceeds the store's multipart part limit")
