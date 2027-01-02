package sandboxbucket_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/bucketmount"
	"github.com/onebox-faas/faas/pkg/s3gateway"
	"github.com/onebox-faas/faas/pkg/sandboxbucket"
	"github.com/onebox-faas/faas/pkg/sandboxprivate"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const (
	publicHost = "s3.example.test"
	region     = "eu-1"
	accessKey  = "GRGWAAAAAAAAAAAAAAAA"
	secretKey  = "secret-key-of-the-test"
	keyPrefix  = "sets/a b+c/"
)

type fakeStore struct {
	mu       sync.Mutex
	denied   bool
	down     bool
	tickets  map[string]agentstore.SandboxBucketRead
	recorded chan string
}

func (s *fakeStore) AuthorizeSandboxBucketRead(_ context.Context, r agentstore.SandboxBucketRead, ticket []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.denied {
		return agentstore.ErrNotFound
	}
	if s.down {
		return errors.New("the database is restarting")
	}
	s.tickets[string(ticket)] = r
	return nil
}

func (s *fakeStore) SetSandboxBucketError(_ context.Context, _ string, _ int, code string) error {
	s.recorded <- code
	return nil
}

// world is a gateway between a client of the guest and fakes of apid and the
// node's storage gateway.
type world struct {
	store   *fakeStore
	issued  atomic.Int32
	expires time.Duration
	// storage answers a request whose signature is good.
	storage http.HandlerFunc
	client  *bucketmount.Client
	header  sandboxprivate.Header
	front   string
}

func newWorld(t *testing.T) *world {
	t.Helper()
	w := &world{store: &fakeStore{tickets: map[string]agentstore.SandboxBucketRead{}, recorded: make(chan string, 16)}, expires: 30 * time.Minute,
		header: sandboxprivate.Header{SandboxID: "sb", AccountID: "acct", NodeID: "node", Instance: "vm", Bucket: true}}
	apid := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		hash := string(sandboxbucket.Hash(r.Header.Get(sandboxbucket.TicketHeader)))
		w.store.mu.Lock()
		_, ok := w.store.tickets[hash]
		delete(w.store.tickets, hash)
		w.store.mu.Unlock()
		if r.Method != http.MethodPost || r.URL.Path != sandboxbucket.CredentialPath || !ok {
			rw.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.issued.Add(1)
		_ = json.NewEncoder(rw).Encode(sandboxbucket.Credential{AccessKeyID: accessKey, SecretAccessKey: secretKey, ExpiresAt: time.Now().Add(w.expires),
			Bucket: "data", KeyPrefix: keyPrefix, Endpoint: "https://" + publicHost, Region: region})
	}))
	t.Cleanup(apid.Close)
	storage := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.Host != publicHost {
			t.Errorf("host = %q", r.Host)
		}
		if _, err := s3gateway.VerifyHeaderSignature(r.Context(), r, accessKey, secretKey, region, time.Now()); err != nil {
			t.Errorf("%s: signature: %v", r.URL, err)
		}
		w.storage(rw, r)
	}))
	t.Cleanup(storage.Close)
	g := sandboxbucket.New(w.store, apid.URL, storage.URL, sandboxbucket.NewMetrics(nil), slog.New(slog.DiscardHandler))
	front := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) { g.ServeBucket(rw, r, w.header) }))
	t.Cleanup(front.Close)
	w.front = front.URL
	w.client = bucketmount.NewClient(2, 4, func(ctx context.Context) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", front.Listener.Addr().String())
	})
	return w
}

func (w *world) get(t *testing.T, path string) int {
	t.Helper()
	resp, err := http.Get(w.front + path) //nolint:noctx // a test's own server
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	return resp.StatusCode
}

func (w *world) wantRecorded(t *testing.T, code string) {
	t.Helper()
	select {
	case got := <-w.store.recorded:
		if got != code {
			t.Errorf("recorded %q, want %q", got, code)
		}
	case <-time.After(5 * time.Second):
		t.Errorf("%q was not recorded", code)
	}
}

func TestObjectsAndListingsAreSignedBelowThePrefix(t *testing.T) {
	w := newWorld(t)
	w.storage = func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/data/"+keyPrefix+"x y/ü+?.bin" || r.Header.Get("Range") != "bytes=2-4" || r.Header.Get("If-Match") != `"v1"` {
			t.Errorf("asked for %q %v", r.URL.Path, r.Header)
		}
		rw.Header().Set("Content-Range", "bytes 2-4/9")
		rw.Header().Set("ETag", `"v1"`)
		rw.Header().Set("X-Amz-Meta-Secret", "kept back")
		rw.WriteHeader(http.StatusPartialContent)
		_, _ = rw.Write([]byte("cde"))
	}
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, w.front+"/2/object?"+url.Values{"key": {"x y/ü+?.bin"}}.Encode(), nil)
	req.Header.Set("Range", "bytes=2-4")
	req.Header.Set("If-Match", `"v1"`)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent || string(body) != "cde" || resp.Header.Get("Content-Range") != "bytes 2-4/9" || resp.Header.Get("X-Amz-Meta-Secret") != "" {
		t.Errorf("got %s %q %v", resp.Status, body, resp.Header)
	}

	w.storage = func(rw http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.URL.Path != "/data" || q.Get("prefix") != keyPrefix+"dir/" || q.Get("delimiter") != "/" || q.Get("max-keys") != "10" {
			t.Errorf("listed %s", r.URL)
		}
		_, _ = io.WriteString(rw, `<ListBucketResult><Prefix>`+strings.ReplaceAll(url.QueryEscape(keyPrefix+"dir/"), "+", "%20")+`</Prefix><Contents><Key>`+
			strings.ReplaceAll(url.QueryEscape(keyPrefix+"dir/one"), "+", "%20")+`</Key><LastModified>2026-01-02T03:04:05Z</LastModified><Size>4</Size></Contents></ListBucketResult>`)
	}
	page, err := w.client.List(t.Context(), "dir/", true, "", 10)
	if err != nil || len(page.Objects) != 1 || page.Objects[0].Key != "dir/one" || page.Objects[0].Size != 4 {
		t.Errorf("listing = %+v, %v", page, err)
	}
	if n := w.issued.Load(); n != 1 {
		t.Errorf("%d credentials for two requests", n)
	}
}

func TestCredentialIsReplacedOnce(t *testing.T) {
	w := newWorld(t)
	asked := 0
	w.storage = func(rw http.ResponseWriter, _ *http.Request) {
		if asked++; asked == 1 {
			rw.WriteHeader(http.StatusForbidden)
		}
	}
	if status := w.get(t, "/0/object?key=a"); status != http.StatusOK || w.issued.Load() != 2 {
		t.Errorf("got %d with %d credentials", status, w.issued.Load())
	}
	w.storage = func(rw http.ResponseWriter, _ *http.Request) { rw.WriteHeader(http.StatusForbidden) }
	if status := w.get(t, "/0/object?key=a"); status != http.StatusForbidden || w.issued.Load() != 3 {
		t.Errorf("refused twice: %d with %d credentials", status, w.issued.Load())
	}
	w.wantRecorded(t, api.SandboxBucketErrorDenied)
}

func TestCredentialIsRenewedAndIsPerInstance(t *testing.T) {
	w := newWorld(t)
	w.storage = func(http.ResponseWriter, *http.Request) {}
	w.get(t, "/0/object?key=a")
	w.header.Instance = "vm-2"
	w.get(t, "/0/object?key=a")
	if n := w.issued.Load(); n != 2 {
		t.Errorf("%d credentials for two instances", n)
	}
	w.expires = time.Minute // inside the renewal margin
	w.get(t, "/1/object?key=a")
	w.get(t, "/1/object?key=a")
	if n := w.issued.Load(); n != 4 {
		t.Errorf("%d credentials, want one for each read near expiry", n)
	}
}

func TestAWorkingCredentialOutlivesAFailedRenewal(t *testing.T) {
	w := newWorld(t)
	w.storage = func(http.ResponseWriter, *http.Request) {}
	w.expires = time.Minute // inside the renewal margin
	w.get(t, "/0/object?key=a")
	w.store.down = true
	for range 2 {
		if got := w.get(t, "/0/object?key=a"); got != http.StatusOK {
			t.Errorf("a read with a working credential got %d", got)
		}
	}
	if got := w.get(t, "/1/object?key=a"); got != http.StatusServiceUnavailable {
		t.Errorf("a folder without a credential got %d", got)
	}
	// Access taken away is not a failed renewal.
	w = newWorld(t)
	w.storage = func(http.ResponseWriter, *http.Request) {}
	w.expires = time.Minute
	w.get(t, "/0/object?key=a")
	w.store.denied = true
	if got := w.get(t, "/0/object?key=a"); got != http.StatusForbidden {
		t.Errorf("a denied session got %d", got)
	}
}

func TestDeniedSession(t *testing.T) {
	w := newWorld(t)
	w.storage = func(http.ResponseWriter, *http.Request) { t.Error("a denied session reached storage") }
	w.store.denied = true
	if _, err := w.client.List(t.Context(), "", true, "", 10); !errors.Is(err, bucketmount.ErrDenied) {
		t.Errorf("list: %v", err)
	}
	w.wantRecorded(t, api.SandboxBucketErrorDenied)
	// The reason is written at most once a minute.
	w.get(t, "/2/object?key=a")
	select {
	case got := <-w.store.recorded:
		t.Errorf("recorded %q again", got)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestStorageAnswers(t *testing.T) {
	for _, tc := range []struct {
		status, want int
		recorded     string
	}{
		{http.StatusNotFound, http.StatusNotFound, ""},
		{http.StatusPreconditionFailed, http.StatusPreconditionFailed, ""},
		{http.StatusRequestedRangeNotSatisfiable, http.StatusRequestedRangeNotSatisfiable, ""},
		{http.StatusPaymentRequired, bucketmount.StatusLimit, api.SandboxBucketErrorLimit},
		{http.StatusServiceUnavailable, http.StatusServiceUnavailable, api.SandboxBucketErrorUnavailable},
		{http.StatusInternalServerError, http.StatusServiceUnavailable, api.SandboxBucketErrorUnavailable},
		{http.StatusFound, http.StatusBadRequest, ""},
	} {
		w := newWorld(t)
		w.storage = func(rw http.ResponseWriter, _ *http.Request) { rw.WriteHeader(tc.status) }
		if got := w.get(t, "/0/object?key=a"); got != tc.want {
			t.Errorf("%d became %d, want %d", tc.status, got, tc.want)
		}
		if tc.recorded != "" {
			w.wantRecorded(t, tc.recorded)
		}
	}
}

func TestOnlyTheTwoReadsAreServed(t *testing.T) {
	w := newWorld(t)
	w.storage = func(_ http.ResponseWriter, r *http.Request) { t.Errorf("%s reached storage", r.URL) }
	for _, path := range []string{"/", "/x/object?key=a", "/-1/object?key=a", "/99/object?key=a", "/0/object", "/0/other?key=a", "/0/list", "/0/list?max=0",
		"/0/list?max=100000", "/0/object?key=" + strings.Repeat("k", 1025)} {
		if got := w.get(t, path); got != http.StatusBadRequest {
			t.Errorf("%s: %d", path, got)
		}
	}
	for _, method := range []string{http.MethodPut, http.MethodPost, http.MethodDelete, http.MethodHead} {
		req, _ := http.NewRequestWithContext(t.Context(), method, w.front+"/0/object?key=a", nil)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: %s", method, resp.Status)
		}
	}
}

func TestReadsInFlightAreBounded(t *testing.T) {
	w := newWorld(t)
	var now, most atomic.Int32
	w.storage = func(http.ResponseWriter, *http.Request) {
		if n := now.Add(1); n > most.Load() {
			most.Store(n)
		}
		time.Sleep(20 * time.Millisecond)
		now.Add(-1)
	}
	var wg sync.WaitGroup
	for range 4 * api.SandboxBucketReadsInFlight {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if got := w.get(t, "/0/object?key=a"); got != http.StatusOK {
				t.Errorf("got %d", got)
			}
		}()
	}
	wg.Wait()
	if most.Load() > api.SandboxBucketReadsInFlight || w.issued.Load() != 1 {
		t.Errorf("%d at once with %d credentials", most.Load(), w.issued.Load())
	}
}

// A name too long for a key is missing, below the credential's own prefix.
func TestNamesThatCannotBeKeysAreNotFound(t *testing.T) {
	w := newWorld(t)
	w.storage = func(_ http.ResponseWriter, r *http.Request) { t.Errorf("%s reached storage", r.URL) }
	for _, prefix := range []string{strings.Repeat("k", 1025-len(keyPrefix)), strings.Repeat("k", 1025), "caf%E9"} {
		if got := w.get(t, "/0/list?max=1&prefix="+prefix); got != http.StatusNotFound {
			t.Errorf("%.20s: %d", prefix, got)
		}
	}
	w.storage = func(rw http.ResponseWriter, _ *http.Request) { rw.WriteHeader(http.StatusOK) }
	if got := w.get(t, "/0/list?max=1&prefix="+strings.Repeat("k", 1024-len(keyPrefix))); got != http.StatusOK {
		t.Errorf("the longest: %d", got)
	}
}
