// Package gocacheprog is a GOCACHEPROG helper: it keeps the go command's build
// cache on disk and shares it through a remote cache (ADR-20270101141700). A
// build never depends on the remote; an entry it does not serve is a miss.
package gocacheprog

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

const (
	gets           = 32 // at once, from the remote
	uploads        = 16 // at once, to the remote
	maxFailures    = 3  // in a row, before the remote is left alone
	answerTimeout  = 10 * time.Second
	moveTimeout    = 2 * time.Minute
	flushTimeout   = 2 * time.Minute
	maxRequestLine = 64 << 10
)

// Remote is the shared cache. Get returns ErrMiss for an entry it does not
// have and Put returns ErrReadOnly if it may not write.
type Remote interface {
	Get(ctx context.Context, key string) (body io.ReadCloser, outputID string, err error)
	Put(ctx context.Context, key, outputID string, body io.Reader, size int64) error
}

// Answers a Remote gives that are not failures.
var (
	ErrMiss     = errors.New("no such entry")
	ErrReadOnly = errors.New("the shared cache is read only")
)

// request and response are the go command's protocol, documented in
// cmd/go/internal/cacheprog.
type request struct {
	ID       int64
	Command  string
	ActionID []byte `json:",omitempty"`
	OutputID []byte `json:",omitempty"`
	BodySize int64  `json:",omitempty"`
}

type response struct {
	ID            int64
	Err           string     `json:",omitempty"`
	KnownCommands []string   `json:",omitempty"`
	Miss          bool       `json:",omitempty"`
	OutputID      []byte     `json:",omitempty"`
	Size          int64      `json:",omitempty"`
	Time          *time.Time `json:",omitempty"`
	DiskPath      string     `json:",omitempty"`
}

// Helper answers one go command.
type Helper struct {
	disk   *disk
	remote Remote
	// maxBytes is the largest file the remote takes.
	maxBytes int64
	warn     func(string)

	out   *json.Encoder
	outMu sync.Mutex

	getSlots, putSlots chan struct{}
	answering          sync.WaitGroup
	uploading          sync.WaitGroup
	failures           atomic.Int32
	readOnly           atomic.Bool
	gaveUp             sync.Once
}

// New returns a helper that keeps files under dir. A nil remote keeps them on
// this machine only.
func New(dir string, remote Remote, maxBytes int64, warn func(string)) (*Helper, error) {
	d, err := openDisk(dir)
	if err != nil {
		return nil, err
	}
	return &Helper{disk: d, remote: remote, maxBytes: maxBytes, warn: warn,
		getSlots: make(chan struct{}, gets), putSlots: make(chan struct{}, uploads)}, nil
}

// Serve answers requests until the go command closes the cache or its end of
// the pipe.
func (h *Helper) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	h.out = json.NewEncoder(out)
	if err := h.answer(response{KnownCommands: []string{"get", "put", "close"}}); err != nil {
		return err
	}
	uploadCtx, stopUploads := context.WithCancel(ctx)
	defer stopUploads()
	defer h.answering.Wait()
	r := bufio.NewReaderSize(in, maxRequestLine)
	for {
		req, err := readRequest(r)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read the go command's request: %w", err)
		}
		switch req.Command {
		case "get":
			h.answering.Go(func() { _ = h.answer(h.get(ctx, req)) })
		case "put":
			// The body follows the request, so it is read before the next one.
			resp, err := h.put(uploadCtx, req, r)
			if err != nil {
				return err
			}
			if err := h.answer(resp); err != nil {
				return err
			}
		case "close":
			h.answering.Wait()
			h.flush()
			h.disk.trim(time.Now())
			return h.answer(response{ID: req.ID})
		default:
			if err := h.answer(response{ID: req.ID, Err: "unknown command " + req.Command}); err != nil {
				return err
			}
		}
	}
}

func (h *Helper) answer(resp response) error {
	h.outMu.Lock()
	defer h.outMu.Unlock()
	if err := h.out.Encode(resp); err != nil {
		return fmt.Errorf("answer the go command: %w", err)
	}
	return nil
}

func (h *Helper) get(ctx context.Context, req request) response {
	action := hex.EncodeToString(req.ActionID)
	e, ok := h.disk.find(action)
	if !ok {
		e, ok = h.fetch(ctx, action)
	}
	if !ok {
		return response{ID: req.ID, Miss: true}
	}
	id, _ := hex.DecodeString(e.output) // disk and fetch only return valid ones
	return response{ID: req.ID, OutputID: id, Size: e.size, Time: &e.stored, DiskPath: h.disk.object(e.output)}
}

// fetch copies an entry from the remote to disk.
func (h *Helper) fetch(ctx context.Context, action string) (entry, bool) {
	if !h.remoteUp() {
		return entry{}, false
	}
	h.getSlots <- struct{}{}
	defer func() { <-h.getSlots }()
	if !h.remoteUp() {
		return entry{}, false
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	timer := time.AfterFunc(answerTimeout, cancel)
	defer timer.Stop()
	body, output, err := h.remote.Get(ctx, action)
	if errors.Is(err, ErrMiss) {
		h.failures.Store(0)
		return entry{}, false
	}
	if err != nil {
		h.failed(err)
		return entry{}, false
	}
	defer func() { _ = body.Close() }()
	timer.Reset(moveTimeout)
	// The output ID is the file's SHA-256, so a damaged file cannot get in.
	e, err := h.disk.store(action, output, body, -1)
	if err != nil {
		h.failed(err)
		return entry{}, false
	}
	h.failures.Store(0)
	return e, true
}

// put stores an entry on disk and starts its upload. An error means the
// request stream is broken; a disk problem goes into the answer.
func (h *Helper) put(ctx context.Context, req request, r *bufio.Reader) (response, error) {
	var body io.Reader = eofReader{}
	if req.BodySize > 0 {
		if err := skipToQuote(r); err != nil {
			return response{}, err
		}
		q := &quoted{r: r}
		defer func() { _, _ = io.Copy(io.Discard, q) }()
		body = base64.NewDecoder(base64.StdEncoding, q)
	}
	action, output := hex.EncodeToString(req.ActionID), hex.EncodeToString(req.OutputID)
	e, err := h.disk.store(action, output, body, req.BodySize)
	if err != nil {
		return response{ID: req.ID, Err: err.Error()}, nil //nolint:nilerr // the go command gets it
	}
	h.upload(ctx, action, e)
	return response{ID: req.ID, DiskPath: h.disk.object(output)}, nil
}

func (h *Helper) upload(ctx context.Context, action string, e entry) {
	if e.size > h.maxBytes || h.readOnly.Load() || !h.remoteUp() {
		return
	}
	h.uploading.Go(func() {
		select {
		case h.putSlots <- struct{}{}:
			defer func() { <-h.putSlots }()
		case <-ctx.Done():
			return
		}
		if h.readOnly.Load() || !h.remoteUp() {
			return
		}
		ctx, cancel := context.WithTimeout(ctx, moveTimeout)
		defer cancel()
		f, err := os.Open(h.disk.object(e.output)) //nolint:forbidigo // a file of our own cache, named by its SHA-256
		if err != nil {
			return // trimmed by another go command
		}
		defer func() { _ = f.Close() }()
		switch err := h.remote.Put(ctx, action, e.output, f, e.size); {
		case errors.Is(err, ErrReadOnly):
			h.readOnly.Store(true)
		case err != nil:
			h.failed(err)
		default:
			h.failures.Store(0)
		}
	})
}

// flush waits for the uploads, but not forever.
func (h *Helper) flush() {
	done := make(chan struct{})
	go func() { h.uploading.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(flushTimeout):
		h.warn("some build results were not shared: the uploads took too long")
	}
}

func (h *Helper) remoteUp() bool { return h.remote != nil && h.failures.Load() < maxFailures }

// failed counts a failure and, after a few in a row, leaves the remote alone.
func (h *Helper) failed(err error) {
	if h.failures.Add(1) >= maxFailures {
		h.gaveUp.Do(func() { h.warn("building without the shared cache: " + err.Error()) })
	}
}

func readRequest(r *bufio.Reader) (request, error) {
	for {
		line, err := r.ReadSlice('\n')
		if err != nil && (len(line) == 0 || !errors.Is(err, io.EOF)) {
			return request{}, err
		}
		if len(line) <= 1 {
			continue // the end of a body's line
		}
		var req request
		if err := json.Unmarshal(line, &req); err != nil {
			return request{}, err
		}
		return req, nil
	}
}

// skipToQuote reads up to the start of a body. The go command puts an empty
// line before it.
func skipToQuote(r *bufio.Reader) error {
	for {
		switch b, err := r.ReadByte(); {
		case err != nil:
			return fmt.Errorf("read a put's body: %w", err)
		case b == '"':
			return nil
		case b != '\n':
			return fmt.Errorf("a put's body starts with %q, not a quote", b)
		}
	}
}

// quoted reads a JSON string without escapes, up to its closing quote.
type quoted struct {
	r    *bufio.Reader
	done bool
}

func (q *quoted) Read(p []byte) (int, error) {
	if q.done || len(p) == 0 {
		return 0, io.EOF
	}
	if _, err := q.r.Peek(1); err != nil {
		q.done = true
		return 0, io.ErrUnexpectedEOF
	}
	b, _ := q.r.Peek(min(q.r.Buffered(), len(p)))
	for i, c := range b {
		if c == '"' {
			q.done = true
			_, _ = q.r.Discard(i + 1)
			return copy(p, b[:i]), io.EOF
		}
	}
	_, _ = q.r.Discard(len(b)) // b stays valid until the next read
	return copy(p, b), nil
}

type eofReader struct{}

func (eofReader) Read([]byte) (int, error) { return 0, io.EOF }
