package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/onebox-faas/faas/pkg/api"
)

// Workload S3 credentials on the guest's loopback endpoint
// (ADR-20261122191423 slice 2). AWS SDKs read
// AWS_CONTAINER_CREDENTIALS_FULL_URI, which project apply points here for a
// service with a bucket grant. Each request is served from a per-bucket cache
// until five minutes before the credential expires; then the instance trades
// a fresh gregale:bindings token for a new credential at apid. No static key
// is ever written into the app's environment.

const (
	workloadObjectCredentialsPath     = api.WorkloadObjectCredentialsPath
	workloadBindingsAudience          = "gregale:bindings"
	workloadObjectCredentialsMargin   = 5 * time.Minute
	workloadObjectCredentialsMaxBytes = 16 << 10
	defaultWorkloadAPIURL             = "https://api.gregale.dev"
)

var (
	workloadAPIURLMu sync.RWMutex
	workloadAPIURL   = defaultWorkloadAPIURL
)

// rememberWorkloadAPIURL keeps the workload's GREGALE_API_URL (stamped by
// schedd) so the credential exchange talks to the same API as the app.
func rememberWorkloadAPIURL(env []string) {
	for _, kv := range env {
		if value, ok := strings.CutPrefix(kv, "GREGALE_API_URL="); ok && strings.HasPrefix(value, "https://") {
			workloadAPIURLMu.Lock()
			workloadAPIURL = strings.TrimRight(value, "/")
			workloadAPIURLMu.Unlock()
		}
	}
}

func currentWorkloadAPIURL() string {
	workloadAPIURLMu.RLock()
	defer workloadAPIURLMu.RUnlock()
	return workloadAPIURL
}

type identityFetcher func(audience string) (workloadIdentityGuestResponse, error)

const (
	// workloadObjectCredentialsTimeout bounds one exchange with apid, so a
	// hung connection fails the request instead of stalling the SDK.
	workloadObjectCredentialsTimeout = 10 * time.Second
	// workloadObjectCredentialsWriteTimeout replaces the proxy server's
	// shorter WriteTimeout for this route: it covers a token fetch from the
	// host plus one apid exchange, with room to write the answer.
	workloadObjectCredentialsWriteTimeout = workloadIdentityFetchTimeout + workloadObjectCredentialsTimeout + 2*time.Second
	// workloadObjectCredentialsRefusalTTL keeps apid's refusal of a bucket
	// (not granted, not a production instance) for a while, so SDKs that
	// refresh on every client do not send apid a request each time.
	workloadObjectCredentialsRefusalTTL = 30 * time.Second
	// workloadObjectCredentialsOutageTTL keeps apid's 5xx answer (its store
	// is down, ADR-20261210085843 amendment 1) for a few seconds, so SDKs that
	// build a client per request do not add load to a struggling apid.
	workloadObjectCredentialsOutageTTL = 5 * time.Second
)

type workloadObjectCredentials struct {
	identity   identityFetcher
	client     *http.Client
	now        func() time.Time
	generation func() uint64

	// mu guards cache and gen only; fetches run outside it, one per bucket.
	mu     sync.Mutex
	cache  map[string]cachedObjectCredential
	gen    uint64
	flight singleflight.Group
}

// cachedObjectCredential is a credential, or apid's refusal when code is set.
type cachedObjectCredential struct {
	body       []byte
	status     int
	code       string
	detail     string
	expiration time.Time
}

type objectCredentialResult struct {
	body   []byte
	status int
	code   string
	detail string
}

// newWorkloadObjectCredentials serves credentials through client (nil: a
// dedicated client with workloadObjectCredentialsTimeout). generation is the
// guest's restore generation: a restored snapshot drops cached credentials,
// which belong to the instance that took the snapshot, and the client's
// pooled connections, which did not survive the restore.
func newWorkloadObjectCredentials(identity identityFetcher, client *http.Client, now func() time.Time, generation func() uint64) *workloadObjectCredentials {
	if client == nil {
		client = &http.Client{Timeout: workloadObjectCredentialsTimeout, Transport: http.DefaultTransport.(*http.Transport).Clone()}
	}
	return &workloadObjectCredentials{identity: identity, client: client, now: now, generation: generation,
		cache: map[string]cachedObjectCredential{}, gen: generation()}
}

func (c *workloadObjectCredentials) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeIdentityGuestError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	bucket := r.URL.Query().Get("bucket")
	if len(bucket) > 128 {
		writeIdentityGuestError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(workloadObjectCredentialsWriteTimeout))
	result, ok := c.cached(bucket)
	if !ok {
		v, _, _ := c.flight.Do(bucket, func() (any, error) {
			if result, ok := c.cached(bucket); ok {
				return result, nil
			}
			return c.fetch(r, bucket), nil
		})
		result = v.(objectCredentialResult)
	}
	if result.code != "" {
		writeObjectCredentialError(w, result)
		return
	}
	writeObjectCredential(w, result.body)
}

// cached returns bucket's credential while it is valid for more than the
// refresh margin, or apid's recent refusal of it. A restore since the last
// call empties the cache first.
func (c *workloadObjectCredentials) cached(bucket string) (objectCredentialResult, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if gen := c.generation(); gen != c.gen {
		c.gen = gen
		c.cache = map[string]cachedObjectCredential{}
		c.client.CloseIdleConnections()
	}
	cached, ok := c.cache[bucket]
	if !ok {
		return objectCredentialResult{}, false
	}
	if cached.code != "" {
		if !c.now().Before(cached.expiration) {
			return objectCredentialResult{}, false
		}
		return objectCredentialResult{status: cached.status, code: cached.code, detail: cached.detail}, true
	}
	if !c.now().Add(workloadObjectCredentialsMargin).Before(cached.expiration) {
		return objectCredentialResult{}, false
	}
	return objectCredentialResult{body: cached.body}, true
}

func (c *workloadObjectCredentials) store(bucket string, entry cachedObjectCredential) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cache[bucket] = entry
}

// refuse caches apid's refusal of bucket and returns it.
func (c *workloadObjectCredentials) refuse(bucket string, status int, body []byte) objectCredentialResult {
	code, detail := objectCredentialRefusal(status, body)
	c.store(bucket, cachedObjectCredential{status: status, code: code, detail: detail, expiration: c.now().Add(workloadObjectCredentialsRefusalTTL)})
	return objectCredentialResult{status: status, code: code, detail: detail}
}

// outage caches apid's server-side failure for bucket briefly and returns it.
func (c *workloadObjectCredentials) outage(bucket string) objectCredentialResult {
	result := objectCredentialUnavailable("credentials_unavailable")
	c.store(bucket, cachedObjectCredential{status: result.status, code: result.code, expiration: c.now().Add(workloadObjectCredentialsOutageTTL)})
	return result
}

func objectCredentialUnavailable(code string) objectCredentialResult {
	return objectCredentialResult{status: http.StatusServiceUnavailable, code: code}
}

// fetch exchanges a bindings token for a credential at apid.
func (c *workloadObjectCredentials) fetch(r *http.Request, bucket string) objectCredentialResult {
	token, err := c.identity(workloadBindingsAudience)
	if err != nil || token.AccessToken == "" {
		return objectCredentialUnavailable("identity_unavailable")
	}
	reqBody, _ := json.Marshal(api.ObjectWorkloadCredentialRequest{Bucket: bucket})
	req, err := http.NewRequestWithContext(context.WithoutCancel(r.Context()), http.MethodPost, currentWorkloadAPIURL()+"/v1/workload/object-storage/credentials", bytes.NewReader(reqBody))
	if err != nil {
		return objectCredentialUnavailable("credentials_unavailable")
	}
	req.Header.Set("Authorization", "Bearer "+token.AccessToken)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.client.Do(req)
	if err != nil {
		return objectCredentialUnavailable("credentials_unavailable")
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, workloadObjectCredentialsMaxBytes))
	if err != nil {
		return objectCredentialUnavailable("credentials_unavailable")
	}
	switch {
	case resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusBadRequest:
		return c.refuse(bucket, resp.StatusCode, body)
	case resp.StatusCode >= http.StatusInternalServerError:
		return c.outage(bucket)
	case resp.StatusCode != http.StatusOK:
		return objectCredentialUnavailable("credentials_unavailable")
	}
	var parsed api.ObjectWorkloadCredentialResponse
	if json.Unmarshal(body, &parsed) != nil || parsed.AccessKeyID == "" || parsed.SecretAccessKey == "" || parsed.Expiration.IsZero() {
		return objectCredentialUnavailable("credentials_unavailable")
	}
	c.store(bucket, cachedObjectCredential{body: body, expiration: parsed.Expiration})
	return objectCredentialResult{body: body}
}

// objectCredentialRefusal names apid's refusal for the app and passes on
// apid's explanation, so a developer reading the SDK's error learns what to
// change: bindings off for the account (the route answers as missing), a
// caller that may not use bindings (a stage instance), several bucket grants
// and no bucket named, a granted bucket that does not exist, or a bucket the
// app's uses: does not name.
func objectCredentialRefusal(status int, body []byte) (code, detail string) {
	var problem api.Problem
	_ = json.Unmarshal(body, &problem)
	detail = problem.Detail
	switch {
	case problem.Code == api.CodeForbidden:
		return "binding_not_allowed", detail
	case problem.Code == api.CodeWorkloadBucketRequired:
		return "bucket_required", detail
	case problem.Code == api.CodeWorkloadBucketNotFound:
		return "bucket_not_found", detail
	case status == http.StatusNotFound:
		return "bindings_disabled", "cross-app bindings are not enabled for this account"
	default:
		return "bucket_not_granted", detail
	}
}

// writeObjectCredentialError answers with the refusal code and, when apid
// gave one, its explanation.
func writeObjectCredentialError(w http.ResponseWriter, result objectCredentialResult) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(result.status)
	_ = json.NewEncoder(w).Encode(struct {
		Error  string `json:"error"`
		Detail string `json:"detail,omitempty"`
	}{result.code, result.detail})
}

func writeObjectCredential(w http.ResponseWriter, body []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(body)
}
