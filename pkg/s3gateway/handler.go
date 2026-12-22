// Package s3gateway implements Gregale's branded S3-compatible data plane.
// It authenticates Gregale-issued SigV4 credentials and translates logical
// path-style bucket operations onto the immutable provider placement recorded
// by pkg/state. Provider names, endpoints and credentials never cross the
// public response boundary.
package s3gateway

import (
	"context"
	"crypto/md5" // #nosec G501 -- Content-MD5 is an S3 wire-integrity check.
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/prometheus/client_golang/prometheus"
	"golang.org/x/sys/unix"
)

const CredentialSecretNamespace = "object_s3_credential"

const (
	maxDeleteObjectsBodyBytes     = 2 << 20
	maxCompleteMultipartBodyBytes = 4 << 20
)

type Store interface {
	state.ObjectS3CredentialStore
	AdmitObjectURL(context.Context, string, string, string, int64, bool, api.ObjectStoragePolicy) error
}

type Config struct {
	Registry       *objectstorage.Registry
	Store          Store
	RequestMetrics state.ObjectStorageProviderUsageStore
	OpenSecret     func([]byte) (string, error)
	HTTPClient     *http.Client
	Enabled        func() bool
	// Fenced reports a closed object storage restore fence
	// (ADR-20261025111015): the database was restored, so keys it revoked
	// may be valid again. Every request is refused while it is closed,
	// including the deletes Enabled leaves open (bug hunt 33).
	Fenced func() bool
	Host   string
	// RelayHosts are extra Host values accepted only from a loopback peer:
	// the bridge object relay forwards a contained branch guest's request
	// with the Host it signed (ADR-20261031193635 slice 6c).
	RelayHosts  []string
	Region      string
	SpoolDir    string
	MaxPutBytes int64
	// UploadGrants serves ?gregale-upload= grant uploads. Nothing issues
	// grants yet, so the path stays off: an unauthenticated request then never
	// reaches the grant store, and a stray grant row authorizes nothing.
	UploadGrants bool
	// MaxConcurrentPuts bounds local disk consumed by authenticated uploads
	// waiting to be verified or forwarded. Zero selects a conservative default.
	MaxConcurrentPuts int
	// MaxSpoolBytes is an aggregate reservation across in-flight uploads.
	// MinSpoolFreeBytes is retained after each reservation so staging cannot
	// consume the host filesystem's final capacity.
	MaxSpoolBytes     int64
	MinSpoolFreeBytes int64
	Now               func() time.Time
	Log               *slog.Logger
	// ReadAdmitter admits gateway-safety GETs and HEADs from cached
	// decisions and batches their counts; nil keeps the locking admission
	// (ADR-20261030075301). OrgAccess checks organization-fenced
	// credentials for those reads; nil sends them the locking way.
	// AccountLimiter bounds each owner's requests. Credentials, when set,
	// caches GET and HEAD credential resolutions (step 4); nil resolves every
	// request.
	ReadAdmitter   *objectstorage.ReadAdmitter
	OrgAccess      *objectstorage.OrgAccessCache
	AccountLimiter *objectstorage.AccountRequestLimiter
	Credentials    *CredentialCache
	// Transfers paces request and object response bodies to the gateway's
	// share of its node's port; nil leaves them unpaced
	// (ADR-20261031122757 §3).
	Transfers         *objectstorage.TransferLimiter
	MetricsRegisterer prometheus.Registerer
}

type Handler struct {
	metrics         *gatewayAdmissionMetrics
	registry        *objectstorage.Registry
	store           Store
	multipartStore  state.ObjectMultipartUploadStore
	requestMetrics  state.ObjectStorageProviderUsageStore
	readAdmitter    *objectstorage.ReadAdmitter
	orgAccess       *objectstorage.OrgAccessCache
	credentials     *CredentialCache
	accountLimiter  *objectstorage.AccountRequestLimiter
	transfers       *objectstorage.TransferLimiter
	openSecret      func([]byte) (string, error)
	client          *http.Client
	enabled         func() bool
	fenced          func() bool
	host            string
	relayHosts      map[string]bool
	region          string
	spoolDir        string
	maxPutBytes     int64
	uploadGrants    bool
	putSlots        chan struct{}
	slotMu          sync.Mutex
	accountSlots    map[string]int
	slotFreed       chan struct{}
	maxSpoolBytes   int64
	minSpoolFree    int64
	transferTimeout time.Duration
	spoolMu         sync.Mutex
	spoolReserved   int64
	spoolAvailable  func() (uint64, error)
	now             func() time.Time
	log             *slog.Logger
	touchMu         sync.Mutex
	lastTouch       map[string]time.Time
	// overlays caches environment branch bucket overlays (ADR-20261031193635).
	overlays overlayCache
}

func New(c Config) (*Handler, error) {
	if c.Registry == nil || c.Store == nil || c.OpenSecret == nil {
		return nil, errors.New("s3 gateway: registry, store and secret opener are required")
	}
	if c.Registry.Accounting.GatewaySafety() {
		if c.RequestMetrics == nil {
			c.RequestMetrics, _ = c.Store.(state.ObjectStorageProviderUsageStore)
		}
		if _, ok := c.RequestMetrics.(state.ObjectStorageGatewayEgressStore); !ok {
			return nil, errors.New("s3 gateway: gateway safety accounting requires durable request and egress meters")
		}
		if _, ok := c.RequestMetrics.(state.ObjectStorageGatewayRequestStore); !ok {
			return nil, errors.New("s3 gateway: gateway safety accounting requires atomic request admission")
		}
	}
	if c.Host == "" {
		endpoint, err := url.Parse(c.Registry.PublicEndpoint)
		if err != nil {
			return nil, errors.New("s3 gateway: invalid public endpoint")
		}
		c.Host = endpoint.Host
	}
	if c.Region == "" {
		c.Region = c.Registry.PublicRegion
	}
	if c.Host == "" || c.Region == "" || strings.ContainsAny(c.Host, "/\\@") {
		return nil, errors.New("s3 gateway: host and region are required")
	}
	if c.SpoolDir == "" {
		c.SpoolDir = os.TempDir()
	}
	if c.MaxPutBytes == 0 {
		c.MaxPutBytes = c.Registry.MaxSinglePutBytes
	}
	if c.MaxPutBytes < 1 || c.MaxPutBytes > c.Registry.MaxSinglePutBytes {
		return nil, errors.New("s3 gateway: invalid single PUT limit")
	}
	transfer, err := objectstorage.NormalizeObjectTransfer(c.Registry.Transfer, c.MaxPutBytes, c.Registry.MaxPartBytes)
	if err != nil {
		return nil, err
	}
	if c.MaxConcurrentPuts == 0 {
		c.MaxConcurrentPuts = transfer.MaxConcurrentUploads
	}
	if c.MaxConcurrentPuts < 1 || c.MaxConcurrentPuts > api.MaxObjectConcurrentUploads {
		return nil, errors.New("s3 gateway: invalid concurrent PUT limit")
	}
	if c.MaxSpoolBytes == 0 {
		c.MaxSpoolBytes = transfer.MaxSpoolBytes
	}
	if c.MaxSpoolBytes < c.MaxPutBytes || c.MaxSpoolBytes > api.MaxObjectUploadSpoolBytes {
		return nil, errors.New("s3 gateway: invalid aggregate upload spool limit")
	}
	if c.MinSpoolFreeBytes == 0 {
		c.MinSpoolFreeBytes = transfer.MinSpoolFreeBytes
	}
	if c.MinSpoolFreeBytes < 0 || c.MinSpoolFreeBytes > api.MaxObjectUploadSpoolBytes {
		return nil, errors.New("s3 gateway: invalid spool free-space reserve")
	}
	if c.HTTPClient == nil {
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.DisableCompression = true
		transport.ResponseHeaderTimeout = 30 * time.Second
		transport.ExpectContinueTimeout = 5 * time.Second
		c.HTTPClient = &http.Client{Transport: transport, Timeout: c.Registry.TransferTimeout(), CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	if c.Enabled == nil {
		c.Enabled = func() bool { return true }
	}
	if c.Fenced == nil {
		c.Fenced = func() bool { return false }
	}
	if c.Now == nil {
		c.Now = func() time.Time { return time.Now().UTC() }
	}
	if c.Log == nil {
		c.Log = slog.Default()
	}
	return &Handler{
		metrics:  newGatewayAdmissionMetrics(c.MetricsRegisterer),
		registry: c.Registry, store: c.Store, requestMetrics: c.RequestMetrics, readAdmitter: c.ReadAdmitter, orgAccess: c.OrgAccess, credentials: c.Credentials, accountLimiter: c.AccountLimiter, transfers: c.Transfers, openSecret: c.OpenSecret, client: c.HTTPClient,
		multipartStore: multipartStore(c.Store),
		enabled:        c.Enabled, fenced: c.Fenced, host: strings.ToLower(c.Host), relayHosts: relayHostSet(c.RelayHosts), region: c.Region, spoolDir: c.SpoolDir,
		maxPutBytes: c.MaxPutBytes, uploadGrants: c.UploadGrants, putSlots: make(chan struct{}, c.MaxConcurrentPuts),
		maxSpoolBytes: c.MaxSpoolBytes, minSpoolFree: c.MinSpoolFreeBytes,
		transferTimeout: c.Registry.TransferTimeout(),
		spoolAvailable:  func() (uint64, error) { return availableSpoolBytes(c.SpoolDir) },
		now:             c.Now, log: c.Log, lastTouch: map[string]time.Time{}, accountSlots: map[string]int{},
	}, nil
}

func multipartStore(store Store) state.ObjectMultipartUploadStore {
	storeWithMultipart, _ := store.(state.ObjectMultipartUploadStore)
	return storeWithMultipart
}

func (h *Handler) reserveSpool(size int64) bool {
	if size < 0 {
		return false
	}
	h.spoolMu.Lock()
	defer h.spoolMu.Unlock()
	if size > h.maxSpoolBytes-h.spoolReserved {
		return false
	}
	available, err := h.spoolAvailable()
	if err != nil {
		h.log.Warn("S3 upload spool statfs failed", "err", err)
		return false
	}
	// Existing reservations may not have reached disk yet. Count them even
	// when statfs still reports their unwritten space as free.
	required := uint64(h.spoolReserved+size) + uint64(h.minSpoolFree)
	if available < required {
		return false
	}
	h.spoolReserved += size
	return true
}

func availableSpoolBytes(path string) (uint64, error) {
	var stat unix.Statfs_t
	if err := unix.Statfs(path, &stat); err != nil {
		return 0, err
	}
	return uint64(stat.Bavail) * uint64(stat.Bsize), nil
}

func (h *Handler) releaseSpool(size int64) {
	h.spoolMu.Lock()
	h.spoolReserved -= size
	if h.spoolReserved < 0 {
		h.spoolReserved = 0
	}
	h.spoolMu.Unlock()
}

type requestContext struct {
	requestID        string
	credential       state.ObjectS3Credential
	bucket           state.ObjectBucket
	provider         objectstorage.Provider
	signature        sigV4Request
	streaming        *awsChunkedReader
	encryptionConfig objectstorage.EncryptionConfig
	objectLockConfig objectstorage.ObjectLockConfig
	protection       state.ObjectWriteProtectionSnapshot
	encryption       objectstorage.ResolvedObjectEncryption
	copySource       *state.ObjectBucket
	copyGrantID      string
	// overlayAsOf is set on an overlay's source context when the branch
	// reads the source as of its branch point (ADR-20261031193635).
	overlayAsOf time.Time
	// overlayCopyVersion pins a copy-through to the source version an as_of
	// overlay reads (overlay_copy.go).
	overlayCopyVersion string
	// read is set when the cached read admission let this GET or HEAD
	// through; its counts are then batched instead of written.
	read           *objectstorage.AdmittedRead
	readPartNumber int32
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	parent := r.Context()
	ctx, cancel := context.WithTimeout(parent, h.transferTimeout)
	defer cancel()
	r = r.WithContext(ctx)
	h.setTransferDeadlines(w, ctx)
	requestID := strings.ReplaceAll(uuid.NewString(), "-", "")
	w.Header().Set("Server", "Gregale")
	w.Header().Set("x-amz-request-id", requestID)
	// Every answer here is per credential or per signed URL. Cloudflare reads
	// this header and clients do not, so an object's own Cache-Control still
	// reaches the client while the edge never keeps a private response past
	// its URL's expiry or the object's deletion.
	w.Header().Set("Cloudflare-CDN-Cache-Control", "no-store")
	if !h.acceptsHost(r) {
		writeS3Error(w, http.StatusBadRequest, "InvalidRequest", "Use the configured Gregale S3 endpoint with path-style addressing.", r.URL.Path, requestID)
		return
	}
	// A closed restore fence refuses everything, before CORS, signatures and
	// the pre-routes: a key the restore un-revoked must not delete objects
	// or versions the restored database cannot bring back.
	if h.fenced() {
		writeS3Error(w, http.StatusServiceUnavailable, "ServiceUnavailable", "Gregale Object Storage is temporarily unavailable.", r.URL.Path, requestID)
		return
	}
	if h.handleCORS(w, r, requestID) {
		return
	}
	if r.URL.Query().Has(UploadGrantQueryParameter) {
		h.setTransferBody(w, r)
		h.serveUploadGrant(w, r, requestID)
		return
	}
	var parsed sigV4Request
	var presigned bool
	var err error
	switch {
	case r.Header.Get("Authorization") != "" && r.URL.Query().Has("X-Amz-Algorithm"):
		writeS3Error(w, http.StatusForbidden, "InvalidRequest", "Use either header or query authentication, not both.", r.URL.Path, requestID)
		return
	case r.Header.Get("Authorization") != "":
		parsed, err = parseSigV4(r, h.region, h.now())
	case r.URL.Query().Has("X-Amz-Algorithm"):
		presigned = true
		parsed, err = parsePresignedSigV4(r, h.region, h.now())
	default:
		err = errSignature
	}
	if errors.Is(err, errHeadersNotSigned) {
		writeS3Error(w, http.StatusForbidden, "AccessDenied", "There were headers present in the request which were not signed.", r.URL.Path, requestID)
		return
	}
	if err != nil {
		writeS3Error(w, http.StatusForbidden, "SignatureDoesNotMatch", "The request signature we calculated does not match the signature you provided.", r.URL.Path, requestID)
		return
	}
	resolved, err := h.resolveCredential(ctx, r.Method, parsed.AccessKeyID)
	if err != nil && !errors.Is(err, errCredentialSecret) {
		writeS3Error(w, http.StatusForbidden, "InvalidAccessKeyId", "The AWS access key ID you provided does not exist in Gregale.", r.URL.Path, requestID)
		return
	}
	credential, bucket := resolved.credential, resolved.bucket
	backupTransfer := credential.PostgresBackupURL()
	if backupTransfer {
		var stop context.CancelFunc
		ctx, stop = context.WithTimeout(parent, api.ObjectPostgresBackupTransferTimeout)
		defer stop()
		r = r.WithContext(ctx)
	}
	if fence, ok := credentialOrgFence(credential, bucket); ok {
		fenced, release := state.WithOrgAccessFence(ctx, fence)
		defer release(nil)
		ctx = fenced
		r = r.WithContext(ctx)
	}
	if err != nil || presigned && verifyPresignedSigV4(ctx, r, parsed, resolved.secret, h.region) != nil || !presigned && verifySigV4(ctx, r, parsed, resolved.secret, h.region) != nil {
		writeS3Error(w, http.StatusForbidden, "SignatureDoesNotMatch", "The request signature we calculated does not match the signature you provided.", r.URL.Path, requestID)
		return
	}
	if presigned && applyPresignedObjectHeaders(r) != nil {
		writeS3Error(w, http.StatusBadRequest, "InvalidArgument", "The signed object request fields are invalid or ambiguous.", r.URL.Path, requestID)
		return
	}
	if h.accountLimiter != nil && !h.accountLimiter.Allow(bucket) {
		h.metrics.slowDown("request_rate")
		writeS3Error(w, http.StatusServiceUnavailable, "SlowDown", "Please reduce your request rate.", r.URL.Path, requestID)
		return
	}
	if !h.applyBucketCORS(w, r, bucket, requestID) || !h.boundURLRequest(w, r, credential, bucket, requestID) {
		return
	}
	// A key-scoped binding is checked before every route (ADR-20261106114500).
	if !keyScopeAllows(r, credential, bucket) {
		writeS3Error(w, http.StatusForbidden, "AccessDenied", "Access Denied.", r.URL.Path, requestID)
		return
	}
	if backupTransfer {
		// Only a verified, key-bound request may extend the socket deadlines.
		h.setTransferDeadlines(w, ctx)
	}
	h.setTransferBody(w, r)
	if h.routeWriteReceipt(w, r, requestContext{requestID: requestID, credential: credential, bucket: bucket, signature: parsed}) {
		return
	}
	if h.routeLifecycleReadOrRemoval(w, r, requestContext{requestID: requestID, credential: credential, bucket: bucket, signature: parsed}) {
		return
	}
	if h.routeBucketNotifications(w, r, requestContext{requestID: requestID, credential: credential, bucket: bucket, signature: parsed}) {
		return
	}
	bodyLimit := h.maxPutBytes
	if r.Method == http.MethodPut && r.URL.Query().Has("lifecycle") {
		bodyLimit = api.MaxObjectLifecycleBodyBytes
	}
	if r.Method == http.MethodPut && r.URL.Query().Has("encryption") {
		bodyLimit = api.MaxObjectBucketEncryptionBodyBytes
	}
	if r.Method == http.MethodPut && (r.URL.Query().Has("object-lock") || r.URL.Query().Has("retention") || r.URL.Query().Has("legal-hold")) {
		bodyLimit = api.MaxObjectLockBodyBytes
	}
	if r.Method == http.MethodPut && r.URL.Query().Get("uploadId") != "" {
		bodyLimit = h.registry.MaxPartBytes
	}
	streaming, err := prepareAWSChunkedBody(r, parsed, resolved.secret, h.region, bodyLimit)
	if err != nil {
		h.writeAWSChunkedError(w, r, requestID, err)
		return
	}
	backend, err := h.registry.Resolve(bucket.BackendID, bucket.BackendFingerprint)
	if err != nil {
		writeS3Error(w, http.StatusServiceUnavailable, "ServiceUnavailable", "Gregale could not reach this bucket's storage placement.", r.URL.Path, requestID)
		return
	}
	h.touchResolvedCredential(r, credential)
	request := requestContext{requestID: requestID, credential: credential, bucket: bucket, provider: backend.Provider, signature: parsed, streaming: streaming, encryptionConfig: backend.Encryption, objectLockConfig: backend.ObjectLock}
	if credential.URL != nil && credential.URL.SingleUseDownload {
		claims := h.claimDownloadURL(w, r, request)
		if claims == nil {
			return
		}
		defer h.finishDownloadURL(ctx, claims, request)
	}
	h.route(w, r, request)
}

func (h *Handler) touchResolvedCredential(r *http.Request, credential state.ObjectS3Credential) {
	if credential.URL == nil {
		h.touchCredential(r.Context(), credential.ID)
	}
}

func (h *Handler) touchCredential(ctx context.Context, credentialID string) {
	now := h.now().UTC()
	h.touchMu.Lock()
	if last := h.lastTouch[credentialID]; now.Sub(last) < time.Minute {
		h.touchMu.Unlock()
		return
	}
	h.lastTouch[credentialID] = now
	h.touchMu.Unlock()
	// The request's own deadline is the whole transfer budget; a stalled
	// database must not hold the request that long for a last-used stamp.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), api.ObjectCredentialTouchTimeout)
	defer cancel()
	if err := h.store.TouchObjectS3Credential(ctx, credentialID, now); err != nil {
		h.log.Warn("S3 credential last-used update failed", "credential_id", credentialID)
	}
}

func (h *Handler) route(w http.ResponseWriter, r *http.Request, req requestContext) {
	query := operationQuery(r.URL.Query())
	bucketName, key, hasBucket, hasKey, err := parsePath(r.URL.EscapedPath())
	if err != nil {
		writeS3Error(w, http.StatusBadRequest, "InvalidURI", "Could not parse the specified URI.", r.URL.Path, req.requestID)
		return
	}
	if !h.enabled() && !isCleanupRequest(r, query, hasBucket, hasKey) {
		writeS3Error(w, http.StatusServiceUnavailable, "ServiceUnavailable", "Gregale Object Storage is temporarily disabled.", r.URL.Path, req.requestID)
		return
	}
	if !h.validateRequestSemantics(w, r, req, hasKey, query) {
		return
	}
	if hasUnsupportedS3Semantics(r) {
		h.unsupported(w, r, req.requestID)
		return
	}
	if !h.captureWriteProtection(w, r, &req) || !h.captureEncryption(w, r, &req) {
		return
	}
	if !hasBucket {
		if r.Method == http.MethodGet && len(query) == 0 && h.can(req.credential, state.ObjectBucketPermissionRead) {
			// Bucket-level reads are admitted like listings: over the monthly
			// limits, or behind a revoked organization fence, they are refused
			// as every other non-delete request is (bug hunt 33).
			if !h.admit(w, r, req, "__list__", 0, false) {
				return
			}
			writeS3XML(w, http.StatusOK, req.requestID, listAllMyBucketsResult{XMLNS: s3XMLNamespace, Buckets: listBucketsBody{Buckets: []listBucket{{Name: req.bucket.Name, CreationDate: req.bucket.CreatedAt.UTC().Format(time.RFC3339)}}}})
			return
		}
		h.unsupported(w, r, req.requestID)
		return
	}
	if bucketName != req.bucket.Name {
		writeS3Error(w, http.StatusNotFound, "NoSuchBucket", "The specified bucket does not exist.", r.URL.Path, req.requestID)
		return
	}
	if !hasKey {
		h.routeBucket(w, r, req)
		return
	}
	h.routeObject(w, r, req, key)
}

func parsePath(escapedPath string) (bucket, key string, hasBucket, hasKey bool, err error) {
	if escapedPath == "" || escapedPath == "/" {
		return "", "", false, false, nil
	}
	if !strings.HasPrefix(escapedPath, "/") {
		return "", "", false, false, errors.New("missing leading slash")
	}
	parts := strings.SplitN(strings.TrimPrefix(escapedPath, "/"), "/", 2)
	bucket, err = url.PathUnescape(parts[0])
	if err != nil || bucket == "" || strings.Contains(bucket, "/") {
		return "", "", false, false, errors.New("invalid bucket")
	}
	// AWS JavaScript path-style bucket operations use /bucket/ (H9-132).
	// Preserve the original URI for SigV4; classify its empty final segment
	// as the bucket itself because S3 has no empty key.
	if len(parts) == 1 || parts[1] == "" {
		return bucket, "", true, false, nil
	}
	key, err = url.PathUnescape(parts[1])
	if err != nil || !objectstorage.ValidRequestKey(key) {
		return "", "", false, false, errors.New("invalid key")
	}
	return bucket, key, true, true, nil
}

func (h *Handler) routeBucket(w http.ResponseWriter, r *http.Request, req requestContext) {
	query := operationQuery(r.URL.Query())
	query.Del("x-id")
	if query.Has("object-lock") {
		if !queryKeysOnly(query, "object-lock") || len(query["object-lock"]) != 1 || query.Get("object-lock") != "" {
			h.bucketObjectLockError(w, r, req, objectstorage.ErrInvalid)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodPut {
			h.unsupported(w, r, req.requestID)
			return
		}
		h.bucketObjectLock(w, r, req)
		return
	}
	if query.Has("encryption") {
		if !queryKeysOnly(query, "encryption") || len(query["encryption"]) != 1 || query.Get("encryption") != "" {
			h.bucketEncryptionError(w, r, req, objectstorage.ErrInvalid)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodPut && r.Method != http.MethodDelete {
			h.unsupported(w, r, req.requestID)
			return
		}
		h.bucketEncryption(w, r, req)
		return
	}
	if query.Has("lifecycle") {
		if !queryKeysOnly(query, "lifecycle") || len(query["lifecycle"]) != 1 || query.Get("lifecycle") != "" {
			h.lifecycleError(w, r, req, objectstorage.ErrInvalid)
			return
		}
		h.bucketLifecycle(w, r, req)
		return
	}
	if r.Method == http.MethodHead && len(query) == 0 {
		if !h.require(w, req, state.ObjectBucketPermissionRead, r.URL.Path) || !h.admit(w, r, req, "__list__", 0, false) {
			return
		}
		w.WriteHeader(http.StatusOK)
		return
	}
	if r.Method == http.MethodGet && query.Has("location") {
		if !h.require(w, req, state.ObjectBucketPermissionRead, r.URL.Path) || !h.admit(w, r, req, "__list__", 0, false) {
			return
		}
		writeS3XML(w, http.StatusOK, req.requestID, struct {
			XMLName xml.Name `xml:"LocationConstraint"`
			XMLNS   string   `xml:"xmlns,attr"`
			Value   string   `xml:",chardata"`
		}{XMLNS: s3XMLNamespace, Value: h.region})
		return
	}
	if r.Method == http.MethodGet && query.Has("uploads") {
		h.listMultipartUploads(w, r, req)
		return
	}
	if query.Has("versioning") && (r.Method == http.MethodGet || r.Method == http.MethodPut) && queryKeysOnly(query, "versioning") && query.Get("versioning") == "" {
		h.bucketVersioning(w, r, req)
		return
	}
	if r.Method == http.MethodGet && query.Has("versions") {
		h.listObjectVersions(w, r, req, query)
		return
	}
	if r.Method == http.MethodPost && query.Has("delete") {
		if !queryKeysOnly(query, "delete") {
			h.unsupported(w, r, req.requestID)
			return
		}
		h.deleteObjects(w, r, req)
		return
	}
	if r.Method == http.MethodGet && query.Get("list-type") == "2" {
		h.listObjectsV2(w, r, req, query)
		return
	}

	h.unsupported(w, r, req.requestID)
}

func validDelimiter(delimiter string) bool {
	if delimiter == "" {
		return true
	}
	if !utf8.ValidString(delimiter) || len(delimiter) > api.MaxObjectS3DelimiterBytes {
		return false
	}
	count := 0
	for _, r := range delimiter {
		if r < 32 || r == 127 {
			return false
		}
		count++
	}
	return count == 1
}

func (h *Handler) routeObject(w http.ResponseWriter, r *http.Request, req requestContext, key string) {
	query := operationQuery(r.URL.Query())
	query.Del("x-id")
	if query.Has("attributes") {
		if r.Method != http.MethodGet || !queryKeysOnly(query, "attributes", "versionId") || len(query["attributes"]) != 1 || query.Get("attributes") != "" || query.Has("versionId") && len(query["versionId"]) != 1 {
			h.unsupported(w, r, req.requestID)
			return
		}
		h.objectAttributes(w, r, req, key)
		return
	}
	if query.Has("retention") || query.Has("legal-hold") {
		kind := "retention"
		if query.Has("legal-hold") {
			kind = "legal_hold"
		}
		h.objectVersionProtection(w, r, req, key, kind)
		return
	}
	if query.Has("tagging") {
		if !queryKeysOnly(query, "tagging", "versionId") {
			h.unsupported(w, r, req.requestID)
			return
		}
		h.objectTags(w, r, req, key)
		return
	}
	if query.Has("versionId") {
		if r.Method == http.MethodDelete && queryKeysOnly(query, "versionId") {
			h.deleteVersion(w, r, req, key, query.Get("versionId"))
			return
		}
		if (r.Method != http.MethodGet && r.Method != http.MethodHead) ||
			!queryKeysOnly(query, "versionId", "partNumber", responseDispositionQuery) ||
			len(query[responseDispositionQuery]) > 1 || (query.Has("partNumber") && query.Has(responseDispositionQuery)) {
			h.unsupported(w, r, req.requestID)
			return
		}
		if len(query["versionId"]) != 1 || query.Get("versionId") == "" {
			writeS3Error(w, 400, "InvalidArgument", "The version ID is invalid.", r.URL.Path, req.requestID)
			return
		}
		if query.Has("partNumber") {
			if req.credential.URL == nil || req.credential.URL.DownloadPart == nil {
				h.unsupported(w, r, req.requestID)
				return
			}
			part, ok := objectPartReadNumber(w, r, req.requestID)
			if !ok {
				return
			}
			req.readPartNumber = part
		}
		if !h.require(w, req, state.ObjectBucketPermissionRead, r.URL.Path) || !admitResponseDisposition(w, r, req, query) {
			return
		}
		h.download(w, r, req, key)
		return
	}
	if uploadID := query.Get("uploadId"); uploadID != "" {
		switch r.Method {
		case http.MethodPut:
			if !queryKeysOnly(query, "uploadId", "partNumber") || query.Get("partNumber") == "" {
				h.writeMultipartError(w, r, req, objectstorage.ErrInvalid, "InvalidArgument")
				return
			}
			if r.Header.Get("X-Amz-Copy-Source") != "" {
				h.copyMultipartPart(w, r, req, key, uploadID, query.Get("partNumber"))
			} else {
				h.uploadMultipartPart(w, r, req, key, uploadID, query.Get("partNumber"))
			}
		case http.MethodGet:
			if !queryKeysOnly(query, "uploadId", "part-number-marker", "max-parts") {
				h.writeMultipartError(w, r, req, objectstorage.ErrInvalid, "InvalidArgument")
				return
			}
			h.listMultipartParts(w, r, req, key, uploadID, query)
		case http.MethodPost:
			if !queryKeysOnly(query, "uploadId") {
				h.writeMultipartError(w, r, req, objectstorage.ErrInvalid, "InvalidArgument")
				return
			}
			h.completeMultipart(w, r, req, key, uploadID)
		case http.MethodDelete:
			if !queryKeysOnly(query, "uploadId") {
				h.writeMultipartError(w, r, req, objectstorage.ErrInvalid, "InvalidArgument")
				return
			}
			h.abortMultipart(w, r, req, key, uploadID)
		default:
			h.unsupported(w, r, req.requestID)
		}
		return
	}
	if r.Method == http.MethodPost && query.Has("uploads") {
		if !queryKeysOnly(query, "uploads") {
			h.writeMultipartError(w, r, req, objectstorage.ErrInvalid, "InvalidArgument")
			return
		}
		h.initiateMultipart(w, r, req)
		return
	}
	if query.Has("partNumber") && len(query) == 1 && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		part, ok := objectPartReadNumber(w, r, req.requestID)
		if !ok {
			return
		}
		req.readPartNumber = part
	} else if len(query) != 0 && !dispositionOverrideQuery(r, query) {
		h.unsupported(w, r, req.requestID)
		return
	}
	if r.Method == http.MethodPut && r.Header.Get("X-Amz-Copy-Source") != "" {
		h.copyObject(w, r, req, key)
		return
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		if !h.require(w, req, state.ObjectBucketPermissionRead, r.URL.Path) || !admitResponseDisposition(w, r, req, query) || !h.admitRead(w, r, &req, key) {
			return
		}
		h.download(w, r, req, key)
	case http.MethodPut:
		if !h.require(w, req, state.ObjectBucketPermissionWrite, r.URL.Path) {
			return
		}
		h.upload(w, r, req, key)
	case http.MethodDelete:
		h.deleteCurrentObject(w, r, req, key)
	default:
		h.unsupported(w, r, req.requestID)
	}
}

// bucketSettingsPermission is the access needed to change a bucket-wide
// setting (object lock, lifecycle, notifications, encryption, versioning)
// or an object's retention and legal hold. AWS keeps these apart from
// PutObject; here only a customer-created read_write key holds it. A
// write-only key handed to an uploader, and a compute-binding key delivered
// into an app's VM (possibly scoped to a prefix), still upload and delete
// objects but cannot lock the bucket under 100-year retention, expire every
// object, or point notifications at the account's other apps.
const bucketSettingsPermission = "bucket_settings"

func (h *Handler) can(credential state.ObjectS3Credential, permission string) bool {
	if permission == bucketSettingsPermission {
		// A rotation stage keeps a compute binding's previous key without
		// the binding's app ID; it is still a compute key.
		return credential.Permission == state.ObjectBucketPermissionReadWrite && credential.ManagedAppID == "" &&
			credential.RotationParentID == "" && credential.KeyPrefix == ""
	}
	return credential.Permission == permission || credential.Permission == state.ObjectBucketPermissionReadWrite
}

func (h *Handler) require(w http.ResponseWriter, req requestContext, permission, resource string) bool {
	if h.can(req.credential, permission) {
		return true
	}
	writeS3Error(w, http.StatusForbidden, "AccessDenied", "Access Denied.", resource, req.requestID)
	return false
}

// credentialOrgFence is the organization access fence of a credential its
// issuer made for an organization's bucket.
func credentialOrgFence(credential state.ObjectS3Credential, bucket state.ObjectBucket) (state.OrgAccessFence, bool) {
	if credential.IssuerAccountID == "" || bucket.OrgID == "" {
		return state.OrgAccessFence{}, false
	}
	return state.OrgAccessFence{OrgID: bucket.OrgID, AccountID: credential.IssuerAccountID, Revision: credential.IssuerAccessRevision}, true
}

// admitRead admits a GET or HEAD from the cached read decision under
// gateway-safety accounting (ADR-20261030075301). A credential's organization
// access fence is checked against cached membership revisions (step 3); a
// gateway without that cache admits fenced reads through the locking path.
func (h *Handler) admitRead(w http.ResponseWriter, r *http.Request, req *requestContext, key string) bool {
	fence, fenced := credentialOrgFence(req.credential, req.bucket)
	if h.readAdmitter == nil || !h.registry.Accounting.GatewaySafety() || fenced && h.orgAccess == nil {
		return h.admit(w, r, *req, key, 0, false)
	}
	if fenced {
		if err := h.orgAccess.Check(r.Context(), fence); err != nil {
			return h.writeAdmissionError(w, r, *req, err)
		}
	}
	admitted, err := h.readAdmitter.AdmitRead(r.Context(), req.bucket)
	if err != nil {
		return h.writeAdmissionError(w, r, *req, err)
	}
	req.read = &admitted
	return true
}

func (h *Handler) admit(w http.ResponseWriter, r *http.Request, req requestContext, key string, size int64, put bool) bool {
	return h.writeAdmissionError(w, r, req, h.store.AdmitObjectURL(r.Context(), req.bucket.AccountID, req.bucket.ID, key, size, put, h.registry.Accounting))
}

func (h *Handler) writeAdmissionError(w http.ResponseWriter, r *http.Request, req requestContext, err error) bool {
	if err != nil {
		status, code, message := http.StatusServiceUnavailable, "ServiceUnavailable", "Object storage accounting is temporarily unavailable."
		if errors.Is(err, state.ErrOrgAccessRevoked) {
			status, code, message = http.StatusForbidden, "AccessDenied", "The storage credential is no longer authorized."
		} else if errors.Is(err, state.ErrObjectBudget) {
			status, code, message = http.StatusPaymentRequired, "AccountProblem", objectBudgetMessage(err)
		} else if limit := (*state.ObjectStorageLimitError)(nil); errors.As(err, &limit) && limit.Kind == "account_bytes" && errors.Is(err, state.ErrObjectCapacity) {
			// ADR-20261101214152: the account's ceiling, which support can raise.
			status, code, message = http.StatusConflict, "OperationAborted", fmt.Sprintf("The account would store more than its object storage ceiling: limit %d bytes, observed %d. Delete objects, or ask support for a higher ceiling. See %s.", limit.Limit, limit.Observed, api.ObjectStorageLimitsDocsURL)
		} else if errors.Is(err, state.ErrObjectCapacity) {
			status, code, message = http.StatusConflict, "OperationAborted", "The object storage capacity reservation would be exceeded."
		} else if errors.Is(err, state.ErrConflict) {
			status, code, message = http.StatusConflict, "OperationAborted", "The object key or bucket has pending work. Retry after it settles."
		}
		writeS3Error(w, status, code, message, r.URL.Path, req.requestID)
		return false
	}
	return true
}

// objectBudgetMessage names the monthly limit an account reached, its value
// and the usage that reached it, as every limit error must.
func objectBudgetMessage(err error) string {
	var limit *state.ObjectStorageLimitError
	if !errors.As(err, &limit) {
		return "The object storage safety budget has been reached."
	}
	if limit.Kind == "account_bytes" {
		// ADR-20261101214152: downloads stop while the account stores more
		// than its plan's ceiling; listing, HEAD and DELETE still work.
		return fmt.Sprintf("The account stores more than its object storage ceiling: limit %d bytes, observed %d. Delete objects to download again, or ask support for a higher ceiling. See %s.", limit.Limit, limit.Observed, api.ObjectStorageLimitsDocsURL)
	}
	return fmt.Sprintf("The account reached its object storage %s limit for the month: limit %d, observed %d. See %s.", limit.Kind, limit.Limit, limit.Observed, api.ObjectStorageLimitsDocsURL)
}

func (h *Handler) upload(w http.ResponseWriter, r *http.Request, req requestContext, key string) {
	if h.replayURLPut(w, r, req) {
		return
	}
	metadata, err := objectMetadataFromHeaders(r)
	if err != nil {
		writeS3Error(w, http.StatusBadRequest, "InvalidRequest", "The object metadata or tags are invalid.", r.URL.Path, req.requestID)
		return
	}
	if r.ContentLength < 0 {
		writeS3Error(w, http.StatusLengthRequired, "MissingContentLength", "You must provide the Content-Length HTTP header.", r.URL.Path, req.requestID)
		return
	}
	if r.ContentLength > h.maxPutBytes {
		closeUnreadUploadConnection(w, r)
		writeS3Error(w, http.StatusBadRequest, "EntityTooLarge", "Your proposed upload exceeds the maximum allowed object size for a single PUT.", r.URL.Path, req.requestID)
		return
	}
	if req.credential.URL == nil && !h.checkWritePressure(w, r, req, "put", r.ContentLength) {
		return
	}
	upload := h.stageUpload(w, r, req)
	if upload == nil {
		return
	}
	defer upload.cleanup()
	if _, ok := req.provider.(objectstorage.TrackedObjectPresigner); ok || req.credential.URL != nil {
		h.performTrackedGatewayPut(w, r, req, key, upload, metadata)
		return
	}
	if !req.encryption.Empty() {
		h.unsupported(w, r, req.requestID)
		return
	}
	h.performLegacyGatewayPut(w, r, req, key, upload.file, metadata)
}

func (h *Handler) deleteObjects(w http.ResponseWriter, r *http.Request, req requestContext) {
	if !h.require(w, req, state.ObjectBucketPermissionWrite, r.URL.Path) {
		return
	}
	request, ok := h.readDeleteObjects(w, r, req)
	if !ok {
		return
	}
	// The operator kill switch leaves cleanup deletes open, but not a
	// permanent version delete: DELETE ?versionId is refused, and a bulk
	// delete that names versions is refused the same way (bug hunt 33).
	if !h.enabled() && slices.ContainsFunc(request.Objects, func(o deleteObjectTarget) bool { return o.VersionID != "" }) {
		writeS3Error(w, http.StatusServiceUnavailable, "ServiceUnavailable", "Gregale Object Storage is temporarily disabled.", r.URL.Path, req.requestID)
		return
	}

	id, err := deletionRequestID(r, req)
	if err != nil {
		h.providerError(w, r, req, err, "")
		return
	}
	w.Header().Set("X-Gregale-Delete-Id", id)
	result := deleteObjectsResult{XMLNS: s3XMLNamespace}
	for index, entry := range h.deleteBulkTargets(r.Context(), req, request.Objects, id) {
		if entry.err == nil {
			if !request.Quiet {
				result.Deleted = append(result.Deleted, entry.deleted)
			}
			continue
		}
		result.Errors = append(result.Errors, bulkDeleteError(request.Objects[index], entry.err))
	}
	writeS3XML(w, http.StatusOK, req.requestID, result)
}

func (h *Handler) writeAWSChunkedError(w http.ResponseWriter, r *http.Request, requestID string, err error) bool {
	var chunked *awsChunkedError
	if !errors.As(err, &chunked) {
		return false
	}
	writeS3Error(w, chunked.status, chunked.code, chunked.message, r.URL.Path, requestID)
	return true
}

func (h *Handler) copyObject(w http.ResponseWriter, r *http.Request, req requestContext, destinationKey string) {
	if !h.require(w, req, state.ObjectBucketPermissionWrite, r.URL.Path) {
		return
	}
	if !h.validCopyBody(w, r, req) {
		return
	}
	source, err := parseCopySource(r.Header.Get("X-Amz-Copy-Source"))
	if err != nil {
		writeS3Error(w, http.StatusNotFound, "NoSuchKey", "The specified copy source does not exist.", r.URL.Path, req.requestID)
		return
	}
	var authorized bool
	req, authorized = h.authorizeGatewayCopySource(w, r, req, source, false)
	if !authorized {
		return
	}
	copy, ok := gatewayCopyRequest(w, r, req, source.Key, destinationKey)
	if !ok {
		return
	}
	copy.SourceProviderVersionID, ok = h.resolveCopyVersion(w, r, copySourceContext(req), source, false)
	if !ok {
		return
	}
	if req.overlayCopyVersion != "" {
		copy.SourceProviderVersionID = req.overlayCopyVersion
	}
	if h.tryTrackedGatewayCopy(w, r, req, copy) {
		return
	}
	copier, ok := req.provider.(objectstorage.ObjectCopier)
	if !ok {
		h.unsupported(w, r, req.requestID)
		return
	}
	if !req.encryption.Empty() {
		h.unsupported(w, r, req.requestID)
		return
	}
	h.performLegacyGatewayCopy(w, r, req, copier, copy)
}

func copyMetadata(r *http.Request, directive string) (objectstorage.ObjectMetadata, error) {
	metadata := objectstorage.ObjectMetadata{}
	if directive == "COPY" {
		for name := range r.Header {
			lower := strings.ToLower(name)
			if strings.HasPrefix(lower, "x-amz-meta-") || lower == "content-type" || lower == "cache-control" || lower == "content-disposition" || lower == "content-encoding" || lower == "content-language" {
				return metadata, objectstorage.ErrInvalid
			}
		}
		return metadata, nil
	}
	metadata.ContentType = r.Header.Get("Content-Type")
	metadata.CacheControl = r.Header.Get("Cache-Control")
	metadata.ContentDisposition = r.Header.Get("Content-Disposition")
	metadata.ContentEncoding = r.Header.Get("Content-Encoding")
	metadata.ContentLanguage = r.Header.Get("Content-Language")
	metadata.Metadata = make(map[string]string)
	for name, values := range r.Header {
		lower := strings.ToLower(name)
		if !strings.HasPrefix(lower, "x-amz-meta-") {
			continue
		}
		if len(values) != 1 {
			return objectstorage.ObjectMetadata{}, objectstorage.ErrInvalid
		}
		key := strings.TrimPrefix(lower, "x-amz-meta-")
		if key == "" {
			return objectstorage.ObjectMetadata{}, objectstorage.ErrInvalid
		}
		metadata.Metadata[key] = values[0]
	}
	return metadata, nil
}

func objectMetadataFromHeaders(r *http.Request) (objectstorage.ObjectMetadata, error) {
	metadata := objectstorage.ObjectMetadata{
		CacheControl: r.Header.Get("Cache-Control"), ContentDisposition: r.Header.Get("Content-Disposition"),
		ContentEncoding: r.Header.Get("Content-Encoding"), ContentLanguage: r.Header.Get("Content-Language"),
		ContentType: r.Header.Get("Content-Type"), Metadata: map[string]string{},
	}
	for name, values := range r.Header {
		lower := strings.ToLower(name)
		if !strings.HasPrefix(lower, "x-amz-meta-") {
			continue
		}
		if len(values) != 1 {
			return objectstorage.ObjectMetadata{}, objectstorage.ErrInvalid
		}
		key := strings.TrimPrefix(lower, "x-amz-meta-")
		if key == "" {
			return objectstorage.ObjectMetadata{}, objectstorage.ErrInvalid
		}
		metadata.Metadata[key] = values[0]
	}
	if raw := r.Header.Get("X-Amz-Tagging"); raw != "" {
		tags, err := objectstorage.ParseObjectTags(raw)
		if err != nil {
			return objectstorage.ObjectMetadata{}, err
		}
		metadata.Tags = tags
	}
	return metadata, objectstorage.ValidateObjectMetadata(metadata)
}

func (h *Handler) download(w http.ResponseWriter, r *http.Request, req requestContext, key string) {
	native, ok := h.resolveReadVersion(w, r, req, key)
	if !ok {
		return
	}
	if native != "" && req.read == nil && !h.admit(w, r, req, key, 0, false) {
		return
	}
	upstream, err := h.prepareGatewayRead(r, req, key, native)
	if err != nil {
		h.providerError(w, r, req, err, key)
		return
	}
	if !h.recordProviderRequest(w, r, req) {
		return
	}
	response, err := h.transferClient(req.credential).Do(upstream)
	objectstorage.NormalizeProviderResponse(req.provider, response)
	if err != nil {
		h.providerError(w, r, req, objectstorage.ErrUnavailable, key)
		return
	}
	defer h.closeResponseBody(response.Body, req.requestID)
	// A key an environment branch never wrote reads through to its parent's
	// bucket (ADR-20261031193635); a delete marker is the branch's own delete.
	if native == "" && (req.credential.URL == nil || req.credential.URL.DownloadPart == nil && req.credential.URL.JobArtifact == nil) &&
		response.StatusCode == http.StatusNotFound && response.Header.Get("X-Amz-Delete-Marker") == "" &&
		h.readThroughOverlay(w, r, req, key) {
		return
	}
	if !h.downloadVersionHeaders(w, r, req, key, native, response) {
		return
	}
	if !validReadChecksumHeaders(response.Header) {
		h.providerError(w, r, req, objectstorage.ErrUnavailable, key)
		return
	}
	h.writeGatewayRead(w, r, req, key, response)
}

func readVerifiedRequestBody(w http.ResponseWriter, r *http.Request, payloadHash string, maxBytes int64) ([]byte, error) {
	if r.ContentLength > maxBytes {
		return nil, objectstorage.ErrInvalid
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBytes))
	if err != nil {
		return nil, err
	}
	if !isStreamingPayloadHash(payloadHash) && payloadHash != "UNSIGNED-PAYLOAD" {
		sum := sha256.Sum256(body)
		if subtle.ConstantTimeCompare([]byte(hex.EncodeToString(sum[:])), []byte(payloadHash)) != 1 {
			return nil, contentSHA256Mismatch()
		}
	}
	if expected := r.Header.Get("Content-MD5"); expected != "" {
		decoded, decodeErr := base64.StdEncoding.DecodeString(expected)
		// codeql[go/weak-sensitive-data-hashing] -- Content-MD5 is required S3 upload-integrity metadata, not a secret hash.
		sum := md5.Sum(body) // #nosec G401 -- S3 Content-MD5 compatibility.
		if decodeErr != nil || len(decoded) != md5.Size || subtle.ConstantTimeCompare(decoded, sum[:]) != 1 {
			return nil, badAWSChunkDigest()
		}
	}
	if err := verifyRequestChecksum(r.Header, body); err != nil {
		return nil, err
	}
	return body, nil
}

func hasUnsupportedS3Semantics(r *http.Request) bool {
	if r.Method == http.MethodDelete {
		for _, name := range []string{"If-Match", "If-None-Match", "If-Modified-Since", "If-Unmodified-Since", "X-Amz-If-Match-Last-Modified-Time", "X-Amz-If-Match-Size"} {
			if len(r.Header.Values(name)) != 0 {
				return true
			}
		}
	}
	if len(r.Header.Values("X-Amz-Copy-Source")) != 0 && !isCopyRequest(r) {
		return true
	}
	if r.Header.Get("X-Amz-Copy-Source") == "" && (r.Header.Get("X-Amz-Metadata-Directive") != "" || r.Header.Get("X-Amz-Tagging-Directive") != "") {
		return true
	}
	for name := range r.Header {
		if unsupportedS3SemanticName(name) && !supportedCopyHeader(r, name) && !supportedEncryptionHeader(r, name) && !supportedWriteProtectionHeader(r, name) && !supportedMultipartChecksumHeader(r, name) && !privateCannedACL(r, name, r.Header.Values(name)) && !standardStorageClass(r, name, r.Header.Values(name)) {
			return true
		}
	}
	for name, values := range r.URL.Query() {
		if unsupportedS3SemanticName(name) && !privateCannedACL(r, name, values) && !standardStorageClass(r, name, values) {
			return true
		}
	}
	return false
}

// privateCannedACL reports an x-amz-acl on a write that asks for what every
// Gregale object already is: readable only through its bucket's own
// credentials. Upload libraries send it by default, so it is accepted and
// ignored; any other canned ACL, and grants, still answer NotImplemented.
func privateCannedACL(r *http.Request, name string, values []string) bool {
	if !strings.EqualFold(name, "x-amz-acl") || r.Method != http.MethodPut && r.Method != http.MethodPost || len(values) != 1 {
		return false
	}
	return values[0] == "private" || values[0] == "bucket-owner-full-control"
}

// standardStorageClass reports an x-amz-storage-class on a write that names the
// default class, which every Gregale object already has. Backup tools and
// upload libraries send it, so it is accepted and ignored; any other class
// still answers NotImplemented.
func standardStorageClass(r *http.Request, name string, values []string) bool {
	return strings.EqualFold(name, "x-amz-storage-class") && (r.Method == http.MethodPut || r.Method == http.MethodPost) &&
		len(values) == 1 && values[0] == "STANDARD"
}

func unsupportedS3SemanticName(name string) bool {
	name = strings.ToLower(name)
	return name == "x-amz-acl" ||
		strings.HasPrefix(name, "x-amz-grant-") ||
		strings.HasPrefix(name, "x-amz-server-side-encryption") ||
		strings.HasPrefix(name, "x-amz-copy-source-server-side-encryption") ||
		name == "x-amz-storage-class" ||
		strings.HasPrefix(name, "x-amz-object-lock-") ||
		name == "x-amz-website-redirect-location" ||
		name == "x-amz-request-payer" ||
		name == "x-amz-expected-bucket-owner" ||
		name == "x-amz-source-expected-bucket-owner" ||
		strings.HasPrefix(name, "x-amz-copy-source-if-") ||
		name == "x-amz-copy-source-range" ||
		name == "x-amz-checksum-algorithm" ||
		name == "x-amz-bypass-governance-retention" ||
		name == "x-amz-bucket-object-lock-token" ||
		name == "x-amz-mfa"
}

// recordProviderRequest commits the outbound request attempt before it is
// sent. A failed commit blocks the request rather than allowing an
// unaccounted provider call to escape; the resulting 503 is preferable to
// silently under-reporting customer usage.
func (h *Handler) recordProviderRequest(w http.ResponseWriter, r *http.Request, req requestContext) bool {
	if h.requestMetrics == nil || req.read != nil {
		// Unit fixtures may omit persistence. Production s3-gatewayd rejects
		// startup when the configured store lacks this capability. A cached
		// read admission already counted this request.
		return true
	}
	if h.registry.Accounting.GatewaySafety() && r.Method != http.MethodDelete {
		metrics, ok := h.requestMetrics.(state.ObjectStorageGatewayRequestStore)
		if !ok {
			return h.writeAdmissionError(w, r, req, state.ErrObjectUsageStale)
		}
		return h.writeAdmissionError(w, r, req, metrics.ReserveObjectStorageGatewayRequest(r.Context(), req.bucket.ID, h.now().UTC(), h.registry.Accounting))
	}
	if err := h.requestMetrics.RecordObjectStorageProviderRequest(r.Context(), req.bucket.ID, h.now().UTC()); err != nil {
		if errors.Is(err, state.ErrOrgAccessRevoked) {
			return h.writeAdmissionError(w, r, req, err)
		}
		h.log.Warn("S3 provider request metric write failed", "request_id", req.requestID)
		writeS3Error(w, http.StatusServiceUnavailable, "ServiceUnavailable", "Gregale could not record object storage usage.", r.URL.Path, req.requestID)
		return false
	}
	return true
}

func (h *Handler) closeResponseBody(body io.Closer, requestID string) {
	if err := body.Close(); err != nil {
		h.log.Warn("S3 provider response close failed", "request_id", requestID)
	}
}

// keepEdgeFromRewritingHTML marks HTML object responses Cache-Control:
// no-transform on the CDN-proxied profile. Behind Cloudflare a text/html GET
// otherwise came back with the bot-detection script appended (H9-S161: a
// 116-byte object served as 1,054 bytes); the edge leaves no-transform bodies
// alone. The stored directives are kept and only no-transform is added.
func keepEdgeFromRewritingHTML(headers http.Header, profile string) {
	mediaType, _, _ := strings.Cut(headers.Get("Content-Type"), ";")
	mediaType = strings.ToLower(strings.TrimSpace(mediaType))
	if profile != "proxied" || mediaType != "text/html" && mediaType != "application/xhtml+xml" {
		return
	}
	value := strings.TrimSpace(headers.Get("Cache-Control"))
	for _, directive := range strings.Split(value, ",") {
		if strings.EqualFold(strings.TrimSpace(directive), "no-transform") {
			return
		}
	}
	if value == "" {
		headers.Set("Cache-Control", "no-transform")
		return
	}
	headers.Set("Cache-Control", value+", no-transform")
}

func copyObjectHeaders(dst, src http.Header) {
	for _, name := range []string{"Accept-Ranges", "Cache-Control", "Content-Disposition", "Content-Encoding", "Content-Language", "Content-Length", "Content-Range", "Content-Type", "ETag", "Expires", "Last-Modified", "X-Amz-Checksum-Crc32", "X-Amz-Checksum-Crc32c", "X-Amz-Checksum-Crc64nvme", "X-Amz-Checksum-Sha1", "X-Amz-Checksum-Sha256", "X-Amz-Checksum-Type", multipartPartsCountHeader} {
		if value := src.Get(name); value != "" {
			dst.Set(name, value)
		}
	}
	for name, values := range src {
		lower := strings.ToLower(name)
		key := ""
		switch {
		case strings.HasPrefix(lower, "x-amz-meta-"):
			key = strings.TrimPrefix(lower, "x-amz-meta-")
		case strings.HasPrefix(lower, "x-goog-meta-"):
			key = strings.TrimPrefix(lower, "x-goog-meta-")
		default:
			continue
		}
		if key == objectstorage.ReservedObjectTagsMetadataKey || key == objectstorage.ReservedMultipartSessionMetadataKey || key == objectstorage.ReservedUploadReceiptMetadataKey || key == objectstorage.ReservedObjectProtectionMetadataKey || key == objectstorage.ReservedObjectEncryptionMetadataKey || len(values) == 0 {
			continue
		}
		dst.Set("x-amz-meta-"+key, values[0])
		if dst.Get("Access-Control-Allow-Origin") != "" {
			dst.Set("Access-Control-Expose-Headers", dst.Get("Access-Control-Expose-Headers")+", x-amz-meta-"+key)
		}
	}
}

const (
	objectBusyMessage     = "Other work on this bucket is settling. Reduce concurrency or retry shortly."
	objectConflictMessage = "A conflicting operation on this bucket or key must finish first, such as an open multipart upload or a versioning change."
)

func (h *Handler) providerError(w http.ResponseWriter, r *http.Request, req requestContext, err error, key string) {
	resource := r.URL.Path
	if objectLockPlanError(w, r, req, err) {
		return
	}
	if errors.Is(err, objectstorage.ErrPreconditionFailed) {
		writeS3Error(w, http.StatusPreconditionFailed, "PreconditionFailed", "The destination does not satisfy the write condition.", resource, req.requestID)
		return
	}
	if errors.Is(err, state.ErrObjectBucketWriteFenced) {
		writeS3Error(w, http.StatusServiceUnavailable, "ServiceUnavailable", "Bucket writes are temporarily paused for checkpoint capture.", resource, req.requestID)
		return
	}
	if errors.Is(err, state.ErrObjectVersionProtectionPending) {
		w.Header().Set("Retry-After", "30")
		writeS3Error(w, http.StatusConflict, "OperationAborted", "Object version protection is pending.", resource, req.requestID)
		return
	}
	// Contention is the customer's own concurrent work, never a provider
	// outage: SDKs retry SlowDown with backoff, and 409 tells them waiting
	// will not help yet.
	if errors.Is(err, state.ErrObjectBucketTransition) {
		h.metrics.slowDown("bucket_transition")
		// A bucket-wide inventory finishes on its own; SDKs retry SlowDown.
		w.Header().Set("Retry-After", strconv.Itoa(api.ObjectBucketTransitionRetryAfterSeconds))
		writeS3Error(w, http.StatusServiceUnavailable, "SlowDown", objectBusyMessage, resource, req.requestID)
		return
	}
	if errors.Is(err, state.ErrObjectBucketBusy) {
		h.metrics.slowDown("bucket_busy")
		w.Header().Set("Retry-After", "1")
		writeS3Error(w, http.StatusServiceUnavailable, "SlowDown", objectBusyMessage, resource, req.requestID)
		return
	}
	if errors.Is(err, state.ErrConflict) || errors.Is(err, objectstorage.ErrConflict) {
		writeS3Error(w, http.StatusConflict, "OperationAborted", objectConflictMessage, resource, req.requestID)
		return
	}
	if errors.Is(err, objectstorage.ErrNotFound) {
		code, message := "NoSuchKey", "The specified key does not exist."
		if key == "" {
			code, message = "NoSuchBucket", "The specified bucket does not exist."
		}
		writeS3Error(w, http.StatusNotFound, code, message, resource, req.requestID)
		return
	}
	if errors.Is(err, objectstorage.ErrInvalid) {
		writeS3Error(w, http.StatusBadRequest, "InvalidRequest", "The request is invalid.", resource, req.requestID)
		return
	}
	if errors.Is(err, objectstorage.ErrUnsupported) {
		h.unsupported(w, r, req.requestID)
		return
	}
	writeS3Error(w, http.StatusServiceUnavailable, "ServiceUnavailable", "Gregale could not reach this bucket's storage placement.", resource, req.requestID)
}

func (h *Handler) providerHTTPError(w http.ResponseWriter, r *http.Request, req requestContext, status int, key string) {
	switch status {
	case http.StatusNotFound:
		h.providerError(w, r, req, objectstorage.ErrNotFound, key)
	case http.StatusPreconditionFailed:
		writeS3Error(w, status, "PreconditionFailed", "At least one of the preconditions you specified did not hold.", r.URL.Path, req.requestID)
	case http.StatusConflict:
		writeS3Error(w, status, "ConditionalRequestConflict", "A conflicting operation occurred. Retry the request.", r.URL.Path, req.requestID)
	case http.StatusRequestedRangeNotSatisfiable:
		writeS3Error(w, status, "InvalidRange", "The requested range is not satisfiable.", r.URL.Path, req.requestID)
	case http.StatusBadRequest:
		h.providerError(w, r, req, objectstorage.ErrInvalid, key)
	default:
		h.providerError(w, r, req, objectstorage.ErrUnavailable, key)
	}
}

func (h *Handler) unsupported(w http.ResponseWriter, r *http.Request, requestID string) {
	writeS3Error(w, http.StatusNotImplemented, "NotImplemented", "This S3 operation is not implemented by Gregale yet.", r.URL.Path, requestID)
}

func operationQuery(query url.Values) url.Values {
	out := make(url.Values, len(query))
	for key, values := range query {
		if strings.EqualFold(key, "x-id") || strings.HasPrefix(strings.ToLower(key), "x-amz-") {
			continue
		}
		out[key] = append([]string(nil), values...)
	}
	return out
}

func queryKeysOnly(query url.Values, allowed ...string) bool {
	keys := make(map[string]struct{}, len(allowed))
	for _, key := range allowed {
		keys[key] = struct{}{}
	}
	for key, values := range query {
		if _, ok := keys[key]; !ok || len(values) != 1 {
			return false
		}
	}
	return true
}

// acceptsHost admits the configured endpoint, and a relay host only from a
// loopback peer: the relay signs nothing itself, it forwards the guest's
// request unchanged, so the signature still covers the Host the guest used.
func (h *Handler) acceptsHost(r *http.Request) bool {
	host := strings.ToLower(r.Host)
	if host == h.host {
		return true
	}
	return h.relayHosts[host] && IsLoopbackAddress(r.RemoteAddr)
}

func relayHostSet(hosts []string) map[string]bool {
	set := make(map[string]bool, len(hosts))
	for _, host := range hosts {
		if host = strings.ToLower(strings.TrimSpace(host)); host != "" {
			set[host] = true
		}
	}
	return set
}

func IsLoopbackAddress(address string) bool {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (h *Handler) writeGatewayRead(w http.ResponseWriter, r *http.Request, req requestContext, key string, response *http.Response) {
	if response.StatusCode == http.StatusNotModified || response.StatusCode == http.StatusPreconditionFailed {
		copyObjectHeaders(w.Header(), response.Header)
		applyResponseDisposition(w.Header(), r)
		setURLDownloadHeaders(w.Header(), r, req)
		sandboxObjectResponse(w.Header())
		keepEdgeFromRewritingHTML(w.Header(), h.registry.Transfer.Profile)
		w.Header().Del("Content-Length")
		w.WriteHeader(response.StatusCode)
		return
	}
	if req.readPartNumber != 0 {
		switch response.StatusCode {
		case http.StatusNotImplemented, http.StatusRequestedRangeNotSatisfiable:
			writeObjectPartReadError(w, r, req.requestID, response.StatusCode)
			return
		}
		if response.StatusCode >= http.StatusOK && response.StatusCode < http.StatusMultipleChoices &&
			!validObjectPartReadResponse(response, req.readPartNumber) {
			h.providerError(w, r, req, objectstorage.ErrUnavailable, key)
			return
		}
	}
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		if u := req.credential.URL; u != nil && u.Request.PartResumeRange != nil && response.StatusCode == http.StatusNotImplemented {
			h.unsupported(w, r, req.requestID)
			return
		}
		h.providerHTTPError(w, r, req, response.StatusCode, key)
		return
	}
	if !h.verifySignedReadResponse(w, r, req, response) {
		return
	}
	encryption, err := objectstorage.ProviderReadEncryption(req.provider, req.encryptionConfig, req.bucket.AccountID, response.Header)
	if err != nil {
		h.providerError(w, r, req, err, key)
		return
	}
	if req.credential.URL != nil && req.credential.URL.JobArtifact != nil {
		staged, cleanup, ok := h.stageJobArtifact(w, r, req, response)
		if !ok {
			return
		}
		defer cleanup()
		response.Body = staged
	}
	if r.Method == http.MethodGet && h.registry.Accounting.GatewaySafety() {
		reserved := error(state.ErrObjectUsageStale)
		switch {
		case req.read == nil:
			reserved = objectstorage.ReserveGatewayRead(r.Context(), h.requestMetrics, req.bucket.ID, response, h.registry.Accounting, h.now().UTC())
		case !response.Uncompressed:
			reserved = h.readAdmitter.ReserveEgress(*req.read, response.ContentLength)
		}
		if !h.writeAdmissionError(w, r, req, reserved) {
			return
		}
	}
	copyObjectHeaders(w.Header(), response.Header)
	applyResponseDisposition(w.Header(), r)
	setURLDownloadHeaders(w.Header(), r, req)
	sandboxObjectResponse(w.Header())
	keepEdgeFromRewritingHTML(w.Header(), h.registry.Transfer.Profile)
	if u := req.credential.URL; u != nil && (u.Request.ChecksumMode != "" || u.DownloadPart != nil) {
		w.Header().Set("Cache-Control", "private, no-store, no-transform")
	}
	writeEncryptionHeaders(w.Header(), encryption)
	w.WriteHeader(response.StatusCode)
	if r.Method == http.MethodGet {
		body := h.transfers.Reader(r.Context(), response.Body, objectstorage.TransferDownload)
		if h.registry.Accounting.GatewaySafety() {
			body = io.LimitReader(body, response.ContentLength)
		}
		n, _ := io.Copy(w, body)
		if !h.registry.Accounting.GatewaySafety() {
			if err := objectstorage.RecordDeliveredEgress(r.Context(), h.requestMetrics, req.bucket.ID, n, h.now().UTC()); err != nil {
				h.log.Warn("S3 egress metric write failed", "request_id", req.requestID)
			}
		}
	}
}
