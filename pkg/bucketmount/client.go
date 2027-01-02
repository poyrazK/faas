// Package bucketmount shows a bucket as a read-only folder in a sandbox
// (ADR-20261231182920). It runs in the guest, as a process of its own. It
// sends unsigned requests that name a mount by its number; the host adds the
// session's identity, the bucket and the credential.
package bucketmount

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// The gateway's routes, under /<mount number>/. Keys and prefixes are
// relative to the mount.
const (
	ObjectRoute = "object" // GET ?key=, with Range and If-Match
	ListRoute   = "list"   // GET ?prefix=&max=[&dir=1][&cursor=]
	// ListMax is the most names one listing request returns.
	ListMax = 1000
)

// StatusLimit is the gateway's answer for a bucket past a monthly limit.
const StatusLimit = http.StatusInsufficientStorage

var (
	// ErrNotFound: there is no such object.
	ErrNotFound = errors.New("no such object")
	// ErrChanged: the object is not the version that was opened.
	ErrChanged = errors.New("the object changed")
	// ErrDenied: the session may not read the bucket (any more).
	ErrDenied = errors.New("bucket access denied")
	// ErrLimit: the bucket is past a monthly limit.
	ErrLimit = errors.New("bucket limit reached")

	// errStalled: an answer stopped arriving. It is not context.Canceled,
	// which the program would see as an interrupted call and repeat.
	errStalled = errors.New("bucket request: no data arrived in time")
)

const (
	// retryFor is how long a request is repeated after it first failed.
	retryFor       = 60 * time.Second
	retryFirstWait = 100 * time.Millisecond
	retryMaxWait   = 2 * time.Second
	// stallTimeout ends a request that gets no byte for this long.
	stallTimeout = 30 * time.Second
	maxListBytes = 16 << 20
)

// Client reads one mount.
type Client struct {
	http  *http.Client
	base  string
	retry time.Duration
	stall time.Duration
}

// NewClient reads mount number position over connections dial opens, at most
// conns at once.
func NewClient(position, conns int, dial func(context.Context) (net.Conn, error)) *Client {
	return &Client{base: fmt.Sprintf("http://bucket/%d/", position), retry: retryFor, stall: stallTimeout, http: &http.Client{
		Transport: &http.Transport{
			DialContext:     func(ctx context.Context, _, _ string) (net.Conn, error) { return dial(ctx) },
			MaxConnsPerHost: conns, MaxIdleConnsPerHost: conns, IdleConnTimeout: 30 * time.Second,
			ResponseHeaderTimeout: stallTimeout, DisableCompression: true, ReadBufferSize: 256 << 10,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// Object is one listed object. Key is relative to the mount.
type Object struct {
	Key      string
	Size     int64
	ETag     string
	Modified time.Time
}

// Page is one page of a listing.
type Page struct {
	Objects []Object
	// Dirs are the common prefixes, each ending with "/".
	Dirs   []string
	Cursor string // "" on the last page
}

type listResult struct {
	Prefix   string `xml:"Prefix"`
	Contents []struct {
		Key          string `xml:"Key"`
		LastModified string `xml:"LastModified"`
		ETag         string `xml:"ETag"`
		Size         int64  `xml:"Size"`
	} `xml:"Contents"`
	CommonPrefixes []struct {
		Prefix string `xml:"Prefix"`
	} `xml:"CommonPrefixes"`
	IsTruncated bool   `xml:"IsTruncated"`
	Next        string `xml:"NextContinuationToken"`
}

// List returns up to limit names that start with prefix. With dir, names
// below the next "/" collapse into Dirs.
func (c *Client) List(ctx context.Context, prefix string, dir bool, cursor string, limit int) (Page, error) {
	q := url.Values{"prefix": {prefix}, "max": {strconv.Itoa(limit)}}
	if dir {
		q.Set("dir", "1")
	}
	if cursor != "" {
		q.Set("cursor", cursor)
	}
	var page Page
	err := c.retrying(ctx, func(ctx context.Context) (bool, error) {
		body, err := c.get(ctx, ListRoute+"?"+q.Encode(), nil)
		if err != nil {
			return false, err
		}
		defer func() { _ = body.Close() }()
		data, err := io.ReadAll(io.LimitReader(body, maxListBytes))
		if err != nil {
			return false, err
		}
		page, err = parseList(data, prefix)
		return false, err
	})
	return page, err
}

func parseList(data []byte, prefix string) (Page, error) {
	var res listResult
	if err := xml.Unmarshal(data, &res); err != nil {
		return Page{}, fmt.Errorf("bucket listing: %w", err)
	}
	// Names are URL-encoded and start with the mount's own prefix, which the
	// answer's Prefix gives away.
	full, err := url.QueryUnescape(res.Prefix)
	if err != nil || !strings.HasSuffix(full, prefix) {
		return Page{}, errors.New("bucket listing: unexpected prefix")
	}
	root := strings.TrimSuffix(full, prefix)
	relative := func(encoded string) (string, error) {
		name, err := url.QueryUnescape(encoded)
		if err != nil || !strings.HasPrefix(name, root) {
			return "", errors.New("bucket listing: unexpected name")
		}
		return name[len(root):], nil
	}
	var page Page
	for _, o := range res.Contents {
		key, err := relative(o.Key)
		if err != nil {
			return Page{}, err
		}
		modified, _ := time.Parse(time.RFC3339, o.LastModified)
		page.Objects = append(page.Objects, Object{Key: key, Size: o.Size, ETag: o.ETag, Modified: modified})
	}
	for _, p := range res.CommonPrefixes {
		name, err := relative(p.Prefix)
		if err != nil {
			return Page{}, err
		}
		page.Dirs = append(page.Dirs, name)
	}
	if res.IsTruncated {
		if res.Next == "" {
			return Page{}, errors.New("bucket listing: truncated without a cursor")
		}
		page.Cursor = res.Next
	}
	return page, nil
}

// ReadRange writes [off, off+n) of one version of an object to w, as it
// arrives. A broken transfer goes on where it stopped.
func (c *Client) ReadRange(ctx context.Context, key, etag string, off, n int64, w io.Writer) error {
	var done int64
	return c.retrying(ctx, func(ctx context.Context) (bool, error) {
		h := http.Header{"Range": {fmt.Sprintf("bytes=%d-%d", off+done, off+n-1)}}
		if etag != "" {
			h.Set("If-Match", etag)
		}
		body, err := c.get(ctx, ObjectRoute+"?key="+url.QueryEscape(key), h)
		if err != nil {
			return false, err
		}
		defer func() { _ = body.Close() }()
		got, err := io.Copy(w, io.LimitReader(body, n-done))
		done += got
		if err == nil && done < n {
			err = io.ErrUnexpectedEOF
		}
		return got > 0, err
	})
}

// get sends one request. The body it returns ends when no byte came for
// the stall time.
func (c *Client) get(ctx context.Context, path string, h http.Header) (io.ReadCloser, error) {
	ctx, cancel := context.WithCancel(ctx)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path, nil)
	if err != nil {
		cancel()
		return nil, permanent{err}
	}
	for name, values := range h {
		req.Header[name] = values
	}
	resp, err := c.http.Do(req)
	if err != nil {
		cancel()
		return nil, err
	}
	want := http.StatusOK
	if h.Get("Range") != "" {
		want = http.StatusPartialContent
	}
	if resp.StatusCode == want {
		return newStallReader(resp.Body, c.stall, cancel), nil
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	_ = resp.Body.Close()
	cancel()
	switch resp.StatusCode {
	case http.StatusNotFound:
		return nil, permanent{ErrNotFound}
	case http.StatusPreconditionFailed:
		return nil, permanent{ErrChanged}
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, permanent{ErrDenied}
	case StatusLimit:
		return nil, permanent{ErrLimit}
	case http.StatusRequestTimeout, http.StatusTooManyRequests:
		return nil, fmt.Errorf("bucket request: %s", resp.Status)
	}
	err = fmt.Errorf("bucket request: %s", resp.Status)
	if resp.StatusCode < 500 {
		err = permanent{err}
	}
	return nil, err
}

type stallReader struct {
	body    io.ReadCloser
	after   time.Duration
	cancel  context.CancelFunc
	timer   *time.Timer
	stalled atomic.Bool
}

func newStallReader(body io.ReadCloser, after time.Duration, cancel context.CancelFunc) *stallReader {
	r := &stallReader{body: body, after: after, cancel: cancel}
	r.timer = time.AfterFunc(after, func() {
		r.stalled.Store(true)
		cancel()
	})
	return r
}

func (r *stallReader) Read(p []byte) (int, error) {
	n, err := r.body.Read(p)
	if n > 0 {
		r.timer.Reset(r.after)
	}
	if err != nil && !errors.Is(err, io.EOF) && r.stalled.Load() {
		err = errStalled
	}
	return n, err
}

func (r *stallReader) Close() error {
	r.timer.Stop()
	r.cancel()
	return r.body.Close()
}

// permanent is an error no retry helps.
type permanent struct{ error }

func (p permanent) Unwrap() error { return p.error }

// retrying repeats op for the retry time, which starts at the first failure
// and again after every attempt that got further: a slow read that breaks goes
// on. Every request is a read, so a repeat is safe; a restore from a pause
// resets the connections.
func (c *Client) retrying(ctx context.Context, op func(context.Context) (progress bool, err error)) error {
	var until time.Time
	wait := retryFirstWait
	for {
		progress, err := op(ctx)
		if until.IsZero() || progress {
			until, wait = time.Now().Add(c.retry), retryFirstWait
		}
		var stop permanent
		switch {
		case err == nil:
			return nil
		case errors.As(err, &stop):
			return stop.error
		case ctx.Err() != nil:
			return ctx.Err()
		case time.Now().Add(wait).After(until):
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
		wait = min(2*wait, retryMaxWait)
	}
}
