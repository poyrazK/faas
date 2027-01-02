package sandboxbucket

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/bucketmount"
	"github.com/onebox-faas/faas/pkg/sandboxprivate"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const (
	credentialTimeout = 10 * time.Second
	recordTimeout     = 5 * time.Second
	// renewBefore replaces a credential this long before it expires.
	renewBefore = 2 * time.Minute
	// renewRetry is the wait after a renewal failed while the credential works.
	renewRetry = 5 * time.Second
	// writeStall ends an answer the guest has not taken a byte of for this
	// long: a paused VM keeps its connections open.
	writeStall     = 60 * time.Second
	maxCursorBytes = 4096
	maxKeyBytes    = 1024
	emptyBodyHash  = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
)

// Store is what the gateway asks of the database.
type Store interface {
	AuthorizeSandboxBucketRead(ctx context.Context, r agentstore.SandboxBucketRead, ticketSHA256 []byte) error
	SetSandboxBucketError(ctx context.Context, sandboxID string, position int, code string) error
}

// Gateway answers the requests of sessions' bucket folders.
type Gateway struct {
	store Store
	// apid is the control plane's address and storage the node's storage
	// gateway, both plain HTTP.
	apid, storage string
	client        *http.Client
	metrics       *Metrics
	log           *slog.Logger
	now           func() time.Time

	sessions    sessions
	credentials credentials
}

// New returns a gateway that redeems tickets at apid and reads through the
// storage gateway at storage.
func New(store Store, apid, storage string, metrics *Metrics, log *slog.Logger) *Gateway {
	return &Gateway{store: store, apid: strings.TrimSuffix(apid, "/"), storage: strings.TrimSuffix(storage, "/"), metrics: metrics, log: log, now: time.Now,
		client: &http.Client{
			Transport: &http.Transport{MaxIdleConnsPerHost: 256, IdleConnTimeout: 90 * time.Second, ResponseHeaderTimeout: 60 * time.Second,
				DisableCompression: true, ReadBufferSize: 64 << 10},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}}
}

// errDenied: the session may not read the folder.
var errDenied = errors.New("sandbox bucket: access denied")

// ServeBucket answers one request of the session h names. vmmd wrote h; the
// request itself comes from untrusted code.
func (g *Gateway) ServeBucket(w http.ResponseWriter, r *http.Request, h sandboxprivate.Header) {
	started := time.Now()
	read, op, ok := parse(r)
	if !ok {
		http.Error(w, "not a bucket request", http.StatusBadRequest)
		return
	}
	m := agentstore.SandboxBucketRead{SandboxID: h.SandboxID, AccountID: h.AccountID, NodeID: h.NodeID, Instance: h.Instance, Position: read.position}
	release, waited, err := g.sessions.enter(r.Context(), h.SandboxID, h.AccountID, g.now())
	if waited {
		g.metrics.throttled.Inc()
	}
	if err != nil {
		w.Header().Set("Retry-After", "1")
		http.Error(w, "too many bucket requests", http.StatusTooManyRequests)
		g.metrics.observe(op, "throttled", 0, time.Since(started))
		return
	}
	defer release()
	resp, err := g.fetch(r.Context(), m, read)
	if err != nil {
		status, result := http.StatusServiceUnavailable, "error"
		if errors.Is(err, errDenied) {
			status, result = http.StatusForbidden, "denied"
			g.record(m, api.SandboxBucketErrorDenied) //nolint:contextcheck // recorded even when the guest hangs up
		} else if r.Context().Err() == nil {
			g.log.Warn("sandbox bucket read", "sandbox_id", h.SandboxID, "mount", read.position, "err", err)
			g.record(m, api.SandboxBucketErrorUnavailable) //nolint:contextcheck // recorded even when the guest hangs up
		}
		http.Error(w, http.StatusText(status), status)
		g.metrics.observe(op, result, 0, time.Since(started))
		return
	}
	defer func() { _ = resp.Body.Close() }()
	result, n := g.answer(w, m, resp) //nolint:contextcheck // recorded even when the guest hangs up
	g.metrics.observe(op, result, n, time.Since(started))
}

// answer passes the storage gateway's answer on: a success with its body, a
// refusal as the status the guest's helper knows.
func (g *Gateway) answer(w http.ResponseWriter, m agentstore.SandboxBucketRead, resp *http.Response) (result string, n int64) {
	status := resp.StatusCode
	switch {
	case status == http.StatusOK || status == http.StatusPartialContent:
		for _, name := range []string{"Content-Length", "Content-Range", "Etag", "Last-Modified"} {
			if v := resp.Header.Get(name); v != "" {
				w.Header().Set(name, v)
			}
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.WriteHeader(status)
		n, err := io.Copy(&stallWriter{w: w, c: http.NewResponseController(w)}, resp.Body)
		if err != nil {
			// The guest must not take a short body for the whole of it.
			panic(http.ErrAbortHandler)
		}
		return "ok", n
	case status == http.StatusNotFound:
		result = "not_found"
	case status == http.StatusPreconditionFailed:
		result = "changed"
	case status == http.StatusRequestedRangeNotSatisfiable:
		result = "range"
	case status == http.StatusPaymentRequired:
		status, result = bucketmount.StatusLimit, "limit"
		g.record(m, api.SandboxBucketErrorLimit)
	case status == http.StatusForbidden:
		result = "denied"
		g.record(m, api.SandboxBucketErrorDenied)
	case status >= 500:
		// Throttled or down: the helper waits and tries again.
		status, result = http.StatusServiceUnavailable, "unavailable"
		g.record(m, api.SandboxBucketErrorUnavailable)
	default:
		status, result = http.StatusBadRequest, "refused"
	}
	http.Error(w, http.StatusText(status), status)
	return result, 0
}

// fetch sends the signed request. A credential the storage gateway refuses is
// replaced once: it may have outlived a resume on another instance.
func (g *Gateway) fetch(ctx context.Context, m agentstore.SandboxBucketRead, read request) (*http.Response, error) {
	for attempt := 0; ; attempt++ {
		cred, err := g.credentials.get(ctx, m, g.now(), g.issue)
		if err != nil {
			return nil, err
		}
		if read.list && (len(cred.KeyPrefix)+len(read.name) > api.MaxObjectS3ListTextBytes || !utf8.ValidString(read.name)) {
			// No key starts with it, and storage would refuse the question.
			return &http.Response{StatusCode: http.StatusNotFound, Header: http.Header{}, Body: http.NoBody}, nil
		}
		req, err := g.sign(ctx, cred, read)
		if err != nil {
			return nil, err
		}
		resp, err := g.client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("storage gateway: %w", err)
		}
		if resp.StatusCode != http.StatusForbidden || attempt > 0 {
			return resp, nil
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		_ = resp.Body.Close()
		g.credentials.drop(m, cred)
	}
}

// sign builds the upstream request from the credential's bucket and prefix.
// The guest chose only the name below that prefix.
func (g *Gateway) sign(ctx context.Context, c Credential, read request) (*http.Request, error) {
	endpoint, err := url.Parse(c.Endpoint)
	if err != nil || endpoint.Host == "" {
		return nil, errors.New("storage gateway: the credential names no endpoint")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, g.storage+"/"+url.PathEscape(c.Bucket), nil)
	if err != nil {
		return nil, fmt.Errorf("storage gateway: %w", err)
	}
	req.Host = endpoint.Host
	if read.list {
		q := url.Values{"list-type": {"2"}, "encoding-type": {"url"}, "prefix": {c.KeyPrefix + read.name}, "max-keys": {strconv.Itoa(read.max)}}
		if read.dir {
			q.Set("delimiter", "/")
		}
		if read.cursor != "" {
			q.Set("continuation-token", read.cursor)
		}
		req.URL.RawQuery = q.Encode()
	} else {
		key := c.KeyPrefix + read.name
		req.URL.Path, req.URL.RawPath = "/"+c.Bucket+"/"+key, "/"+url.PathEscape(c.Bucket)+"/"+escapeKey(key)
		for name, v := range map[string]string{"Range": read.byteRange, "If-Match": read.ifMatch} {
			if v != "" {
				req.Header.Set(name, v)
			}
		}
	}
	req.Header.Set("X-Amz-Content-Sha256", emptyBodyHash)
	// The gateway verifies the path as sent, like every other signer here.
	signer := v4.NewSigner(func(o *v4.SignerOptions) { o.DisableURIPathEscaping = true })
	if err := signer.SignHTTP(ctx, aws.Credentials{AccessKeyID: c.AccessKeyID, SecretAccessKey: c.SecretAccessKey}, req, emptyBodyHash, "s3", c.Region, g.now().UTC()); err != nil {
		return nil, fmt.Errorf("sign storage request: %w", err)
	}
	return req, nil
}

func escapeKey(key string) string {
	segments := strings.Split(key, "/")
	for i, s := range segments {
		segments[i] = url.PathEscape(s)
	}
	return strings.Join(segments, "/")
}

// issue checks access and writes a ticket in one statement, then redeems it at
// apid.
func (g *Gateway) issue(ctx context.Context, m agentstore.SandboxBucketRead) (Credential, error) {
	ctx, cancel := context.WithTimeout(ctx, credentialTimeout)
	defer cancel()
	ticket, err := NewTicket()
	if err != nil {
		return Credential{}, err
	}
	err = g.store.AuthorizeSandboxBucketRead(ctx, m, Hash(ticket))
	if errors.Is(err, agentstore.ErrNotFound) {
		return Credential{}, errDenied
	}
	if err != nil {
		return Credential{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.apid+CredentialPath, nil)
	if err != nil {
		return Credential{}, fmt.Errorf("bucket credential: %w", err)
	}
	req.Header.Set(TicketHeader, ticket)
	resp, err := g.client.Do(req)
	if err != nil {
		return Credential{}, fmt.Errorf("bucket credential: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return Credential{}, fmt.Errorf("bucket credential: %s", resp.Status)
	}
	var c Credential
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&c); err != nil {
		return Credential{}, fmt.Errorf("bucket credential: %w", err)
	}
	return c, nil
}

// record notes why reads of a folder fail, at most once a minute for each
// folder and reason, without holding up the answer.
func (g *Gateway) record(m agentstore.SandboxBucketRead, code string) {
	if !g.sessions.recordDue(m.SandboxID, m.AccountID, strconv.Itoa(m.Position)+code, g.now()) {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), recordTimeout)
		defer cancel()
		if err := g.store.SetSandboxBucketError(ctx, m.SandboxID, m.Position, code); err != nil {
			g.log.Warn("record sandbox bucket error", "sandbox_id", m.SandboxID, "err", err)
		}
	}()
}

// request is one read the guest asked for. name is a key or a key's start,
// below the folder's prefix.
type request struct {
	position           int
	list, dir          bool
	name, cursor       string
	max                int
	byteRange, ifMatch string
}

// parse takes the two routes of bucketmount.Client and nothing else.
func parse(r *http.Request) (request, string, bool) {
	number, route, ok := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	position, err := strconv.Atoi(number)
	if r.Method != http.MethodGet || !ok || err != nil || position < 0 || position >= api.SandboxBucketMountsPerSession || r.ContentLength > 0 {
		return request{}, "", false
	}
	q := r.URL.Query()
	read := request{position: position}
	switch route {
	case bucketmount.ObjectRoute:
		read.name, read.byteRange, read.ifMatch = q.Get("key"), r.Header.Get("Range"), r.Header.Get("If-Match")
		return read, "object", read.name != "" && len(read.name) <= maxKeyBytes && len(read.byteRange) <= 64 && len(read.ifMatch) <= 256
	case bucketmount.ListRoute:
		read.list, read.dir, read.name, read.cursor = true, q.Get("dir") == "1", q.Get("prefix"), q.Get("cursor")
		read.max, err = strconv.Atoi(q.Get("max"))
		return read, "list", err == nil && read.max >= 1 && read.max <= bucketmount.ListMax && len(read.cursor) <= maxCursorBytes
	}
	return request{}, "", false
}

// stallWriter gives every write its own time limit.
type stallWriter struct {
	w io.Writer
	c *http.ResponseController
}

func (s *stallWriter) Write(p []byte) (int, error) {
	_ = s.c.SetWriteDeadline(time.Now().Add(writeStall))
	return s.w.Write(p)
}
