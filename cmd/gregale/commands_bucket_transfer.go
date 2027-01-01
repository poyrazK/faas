package main

import (
	"context"
	"encoding/xml"
	"errors"
	"flag"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

const bucketUploadUsage = "gregale bucket upload <app> <bucket-id> <key> <file> [--content-type TYPE] [--if-match ETAG | --if-none-match '*'] [--checksum sha256] [--parallel N] [--resume UPLOAD-ID] [--timeout DURATION]"
const bucketDownloadUsage = "gregale bucket download <app> <bucket-id> <key> <file> [--force] [--version-id VERSION] [--parallel N [--resume]] [--timeout DURATION]"
const bucketTransferUsage = "usage: " + bucketUploadUsage + " | " + bucketDownloadUsage

type bucketTransferOptions struct {
	userMetadata, tags                                                 map[string]string
	cacheControl, contentDisposition, contentEncoding, contentLanguage string
	httpMetadataSet, encodingAndLanguageSet                            bool
	action, app, bucket, key, path, contentType, versionID, resumeID   string
	checksumAlgorithm                                                  string
	conditions                                                         api.ObjectWriteConditions
	timeout                                                            time.Duration
	parallel                                                           int
	force, contentTypeSet, resumeDownload                              bool
	beforeUpload                                                       func(id string, multipart bool) error
	multipartProgress                                                  func(confirmedBytes int64, committing bool)
	uploadCatalog                                                      *api.ObjectBucketList
	maxStagedPartBytes                                                 int64
	multipartSourceSHA256                                              string
	multipartSourceStaged                                              bool
	multipartCheckpointDir                                             string
	multipartResumeFingerprint                                         string
	allowLegacyMultipartRecovery                                       bool
}
type bucketTransferResult struct {
	Key       string `json:"key"`
	Path      string `json:"path"`
	Bytes     int64  `json:"size_bytes"`
	UploadID  string `json:"upload_id,omitempty"`
	ETag      string `json:"etag,omitempty"`
	VersionID string `json:"version_id,omitempty"`
	Status    string `json:"status"`
	multipart bool
}

type bucketTransferClient interface {
	BaseURL() string
	GetObjectMultipartUpload(context.Context, string, string, string) (api.ObjectMultipartUpload, error)
	ListObjectMultipartParts(context.Context, string, string, string, int, int) (api.ObjectMultipartPartList, error)
	ListObjectBuckets(context.Context, string) (api.ObjectBucketList, error)
	SignBucketObject(context.Context, string, string, api.ObjectSignRequest) (api.ObjectSignedRequest, error)
	CreateObjectMultipartUpload(context.Context, string, string, api.CreateObjectMultipartUploadRequest) (api.ObjectMultipartUpload, error)
	SignObjectMultipartPart(context.Context, string, string, string, int, api.ObjectMultipartPartSignRequest) (api.ObjectSignedRequest, error)
	CompleteObjectMultipartUpload(context.Context, string, string, string, api.CompleteObjectMultipartUploadRequest) (api.ObjectMultipartUpload, error)
}

func parseBucketTransfer(args []string) (bucketTransferOptions, error) {
	o := bucketTransferOptions{}
	if len(args) < 5 || args[0] != "upload" && args[0] != "download" || !api.ValidAppSlug(args[1]) {
		return o, errors.New("invalid transfer command")
	}
	o.action, o.app, o.bucket, o.key, o.path = args[0], args[1], args[2], args[3], args[4]
	if id, err := uuid.Parse(o.bucket); err != nil || id == uuid.Nil || id.String() != o.bucket || len(o.key) == 0 || len(o.key) > api.MaxObjectS3ListTextBytes || !utf8.ValidString(o.key) || strings.ContainsAny(o.key, "\x00\r\n") || o.path == "" || o.path == "-" {
		return o, errors.New("invalid bucket, key or file")
	}
	fs := newFlagSet("bucket "+o.action, flag.ContinueOnError)
	setFlagOutput(fs, osStderr)
	fs.DurationVar(&o.timeout, "timeout", api.ObjectTransferTimeout, "transfer deadline")
	maxParallel := bucketDownloadMaxWorkers
	if o.action == "upload" {
		maxParallel = bucketUploadMaxWorkers
		fs.StringVar(&o.contentType, "content-type", "application/octet-stream", "object content type")
		fs.StringVar(&o.checksumAlgorithm, "checksum", "", "verify multipart uploads with sha256")
		fs.IntVar(&o.parallel, "parallel", 1, "upload multipart parts concurrently")
		fs.StringVar(&o.resumeID, "resume", "", "resume an owned multipart upload using its local checkpoint")
		fs.StringVar(&o.conditions.IfMatch, "if-match", "", "replace only the matching ETag")
		fs.StringVar(&o.conditions.IfNoneMatch, "if-none-match", "", "use '*' to create only if absent")
	} else {
		fs.StringVar(&o.versionID, "version-id", "", "owned immutable version to download")
		fs.IntVar(&o.parallel, "parallel", 0, "download verified multipart parts in parallel")
		fs.BoolVar(&o.resumeDownload, "resume", false, "save and resume a parallel download after interruption")
		fs.BoolVar(&o.force, "force", false, "replace destination after a complete download")
	}
	if err := fs.Parse(args[5:]); err != nil {
		return o, err
	}
	if fs.NArg() != 0 || o.timeout <= 0 || o.timeout > api.MaxObjectTransferTimeout || len(o.contentType) > 255 || strings.ContainsAny(o.contentType, "\r\n\x00") {
		return o, errors.New("invalid transfer options")
	}
	emptyCondition := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "content-type" {
			o.contentTypeSet = true
		}
		if f.Name == "if-match" && o.conditions.IfMatch == "" || f.Name == "if-none-match" && o.conditions.IfNoneMatch == "" {
			emptyCondition = true
		}
	})
	if emptyCondition || !o.conditions.Valid() {
		return o, errors.New("choose one valid write condition")
	}
	if o.resumeID != "" && !validBucketUploadID(o.resumeID) {
		return o, errors.New("invalid owned upload ID")
	}
	if o.versionID != "" && !validBucketImmutableVersion(o.versionID) {
		return o, errors.New("invalid immutable version selector")
	}
	if flagWasSet(fs, "checksum") {
		if !strings.EqualFold(o.checksumAlgorithm, bucketUploadSHA256) {
			return o, errors.New("--checksum requires sha256")
		}
		o.checksumAlgorithm = bucketUploadSHA256
	}
	if flagWasSet(fs, "parallel") {
		if o.parallel < 1 || o.parallel > maxParallel {
			return o, fmt.Errorf("--parallel must be between 1 and %d", maxParallel)
		}
	}
	if o.resumeDownload && o.parallel == 0 {
		return o, errors.New("--resume requires --parallel for downloads")
	}
	if o.action == "upload" && !o.contentTypeSet {
		o.contentType = uploadContentTypeFor(o.key, o.path)
	}
	return o, nil
}

// uploadContentTypeFor picks the stored type from the key's (else the file's)
// extension when --content-type is not given. Every upload was stored as
// application/octet-stream, so a public bucket served style sheets and
// scripts that browsers refuse under nosniff (prod 2026-11-19).
func uploadContentTypeFor(key, path string) string {
	for _, name := range []string{key, path} {
		if ext := filepath.Ext(name); ext != "" {
			if contentType := mime.TypeByExtension(strings.ToLower(ext)); contentType != "" {
				return contentType
			}
		}
	}
	return "application/octet-stream"
}

func cmdBucketTransfer(args []string) int {
	o, err := parseBucketTransfer(args)
	if err != nil {
		// An over-long key printed only the usage line (prod 2026-11-19).
		printCommandValidation(osStderr, "%v\n", err)
		usage := bucketTransferUsage
		if len(args) > 0 && args[0] == "upload" {
			usage = "usage: " + bucketUploadUsage
		} else if len(args) > 0 && args[0] == "download" {
			usage = "usage: " + bucketDownloadUsage
		}
		PrintUsage(osStderr, usage, "bucket")
		return 1
	}
	c, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	parent := context.Background()
	if o.parallel > 1 {
		var stop context.CancelFunc
		parent, stop = signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM)
		defer stop()
	}
	ctx, cancel := context.WithTimeout(parent, o.timeout)
	defer cancel()
	result, err := runBucketTransfer(ctx, c, o)
	if result.Status != "" {
		if jsonOutput {
			if code := jsonOut(writeJSON(result)); code != 0 {
				return code
			}
		} else {
			_, _ = fmt.Fprintf(osStdout, "%s: %q (%d bytes)\n", result.Status, result.Key, result.Bytes)
			if result.VersionID != "" {
				_, _ = fmt.Fprintf(osStdout, "Version: %s\n", result.VersionID)
			}
			if result.UploadID != "" {
				_, _ = fmt.Fprintf(osStdout, "Upload: %s\n", result.UploadID)
			}
		}
	}
	if err != nil {
		return printErr("Object transfer failed", err)
	}
	return 0
}

func runBucketTransfer(ctx context.Context, c bucketTransferClient, o bucketTransferOptions) (bucketTransferResult, error) {
	if o.action == "download" {
		return downloadBucketFile(ctx, c, o)
	}
	initial, err := os.Lstat(o.path)
	if err != nil || !initial.Mode().IsRegular() {
		return bucketTransferResult{}, errors.New("upload source must be a regular file")
	}
	file, err := openCustomerFile(o.path)
	if err != nil {
		return bucketTransferResult{}, fmt.Errorf("open upload file: %w", err)
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return bucketTransferResult{}, errors.New("upload source must be a regular file")
	}
	return uploadBucketFile(ctx, c, o, file, info.Size())
}

func uploadBucketFile(ctx context.Context, c bucketTransferClient, o bucketTransferOptions, file *os.File, size int64) (bucketTransferResult, error) {
	if o.resumeID != "" {
		result, err := resumeBucketMultipart(ctx, c, o, file, size)
		result.multipart = true
		return result, err
	}
	var catalog api.ObjectBucketList
	if o.uploadCatalog != nil {
		catalog = *o.uploadCatalog
	} else {
		var err error
		catalog, err = c.ListObjectBuckets(ctx, o.app)
		if err != nil {
			return bucketTransferResult{}, err
		}
	}
	if err := validateBucketUploadCatalog(catalog, size); err != nil {
		return bucketTransferResult{}, err
	}
	if size > catalog.MaxSinglePutBytes {
		if !o.conditions.Empty() {
			if !validBucketMultipartConditions(o.conditions) {
				return bucketTransferResult{}, errors.New("multipart --if-match requires one strong, quoted ETag")
			}
			if !slices.ContainsFunc(catalog.Items, func(bucket api.ObjectBucket) bool {
				return bucket.ID == o.bucket && bucket.ConditionalMultipart
			}) {
				return bucketTransferResult{}, errors.New("guarded multipart uploads require a bucket with conditional multipart support")
			}
		}
		if o.checksumAlgorithm != "" && !slices.ContainsFunc(catalog.Items, func(bucket api.ObjectBucket) bool {
			return bucket.ID == o.bucket && bucket.MultipartChecksumSHA256
		}) {
			return bucketTransferResult{}, errors.New("this bucket does not advertise SHA-256 multipart uploads")
		}
		result, err := uploadBucketMultipart(ctx, c, o, file, size)
		result.multipart = result.UploadID != ""
		return result, err
	}
	if o.checksumAlgorithm != "" {
		return bucketTransferResult{}, errors.New("--checksum sha256 requires a multipart upload")
	}
	if o.multipartSourceSHA256 != "" {
		return bucketTransferResult{}, errors.New("part-staged source requires a multipart upload")
	}
	signed, err := c.SignBucketObject(ctx, o.app, o.bucket, api.ObjectSignRequest{
		Method: http.MethodPut, Key: o.key, SizeBytes: &size, ContentType: o.contentType,
		CacheControl: o.cacheControl, ContentDisposition: o.contentDisposition, Metadata: o.userMetadata, Tags: o.tags,
		ContentEncoding: o.contentEncoding, ContentLanguage: o.contentLanguage,
		IfMatch: o.conditions.IfMatch, IfNoneMatch: o.conditions.IfNoneMatch,
	})
	if err != nil {
		return bucketTransferResult{}, err
	}
	result := bucketTransferResult{Key: o.key, Path: o.path, Bytes: size, UploadID: signed.UploadID, Status: "pending"}
	if o.beforeUpload != nil {
		if err := o.beforeUpload(signed.UploadID, false); err != nil {
			return result, err
		}
	}
	response, err := executeBucketCapability(ctx, signed, http.MethodPut, file, size)
	if err != nil {
		return result, err
	}
	defer func() { _ = response.Body.Close() }()
	etag, err := bucketTransferETag(response)
	if err != nil {
		return result, err
	}
	version, err := bucketTransferVersion(response, o.versionID)
	if err != nil {
		return result, err
	}
	result.VersionID = version
	result.ETag, result.Status = etag, "completed"
	return result, nil
}

func validateBucketUploadCatalog(catalog api.ObjectBucketList, size int64) error {
	if !catalog.Enabled || catalog.MaxSinglePutBytes <= 0 || catalog.MaxUploadBytes < catalog.MaxSinglePutBytes {
		return errors.New("bucket uploads are not enabled for this account")
	}
	if size > catalog.MaxUploadBytes {
		return fmt.Errorf("the file is %d bytes; the largest upload is %d bytes (%d MiB)", size, catalog.MaxUploadBytes, catalog.MaxUploadBytes>>20)
	}
	return nil
}

func executeBucketCapability(ctx context.Context, signed api.ObjectSignedRequest, method string, body io.Reader, size int64) (*http.Response, error) {
	response, err := sendBucketCapability(ctx, signed, method, body, size, "gzip")
	if err != nil {
		return nil, err
	}
	if err := checkBucketCapabilityResponse(response, method); err != nil {
		if method == http.MethodPut && response.StatusCode == http.StatusConflict {
			var problem struct {
				XMLName xml.Name `xml:"Error"`
				Code    string   `xml:"Code"`
			}
			if xml.NewDecoder(io.LimitReader(response.Body, 8<<10)).Decode(&problem) == nil &&
				problem.Code == "ConditionalRequestConflict" {
				err = fmt.Errorf("%w: %w", err, errBucketCapabilityConditionalConflict)
			}
		}
		_ = response.Body.Close()
		return nil, err
	}
	return response, nil
}

func checkBucketCapabilityResponse(response *http.Response, method string) error {
	if response.StatusCode < 200 || response.StatusCode >= 300 || method == http.MethodGet && response.StatusCode != http.StatusOK || response.Uncompressed {
		return bucketCapabilityHTTPError(response.StatusCode)
	}
	return nil
}

type bucketCapabilityHTTPError int

func (e bucketCapabilityHTTPError) Error() string {
	return fmt.Sprintf("transfer rejected (HTTP %d)", e)
}

var (
	errBucketCapabilityInterrupted         = errors.New("transfer interrupted; its outcome may be pending")
	errBucketCapabilityExpired             = errors.New("transfer capability expired")
	errBucketCapabilityConditionalConflict = errors.New("S3 ConditionalRequestConflict")
)

// Capability transfers use a fresh unauthenticated client. Neither redirects
// nor automatic retry can replay an admitted PUT or leak its signed URL.
func sendBucketCapability(ctx context.Context, signed api.ObjectSignedRequest, method string, body io.Reader, size int64, acceptEncoding string) (*http.Response, error) {
	u, err := url.Parse(signed.URL)
	if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" || u.Scheme != "https" && (u.Scheme != "http" || u.Hostname() != "127.0.0.1" && u.Hostname() != "localhost" && u.Hostname() != "::1") || signed.Method != method || signed.ExpiresAt.IsZero() {
		return nil, errors.New("invalid transfer capability")
	}
	if !signed.ExpiresAt.After(time.Now()) {
		return nil, errBucketCapabilityExpired
	}
	var stream io.Reader
	if body != nil && size > 0 {
		stream = io.LimitReader(body, size)
	}
	r, err := http.NewRequestWithContext(ctx, method, signed.URL, stream)
	if err != nil {
		return nil, errors.New("invalid transfer request")
	}
	r.ContentLength = size
	r.Header.Set("Accept-Encoding", acceptEncoding)
	for name, value := range signed.Headers {
		if strings.EqualFold(name, "Authorization") || strings.EqualFold(name, "Cookie") || strings.EqualFold(name, "Host") {
			return nil, errors.New("unexpected authentication header in transfer capability")
		}
		if strings.EqualFold(name, "Content-Length") {
			if value != strconv.FormatInt(size, 10) {
				return nil, errors.New("transfer size differs from capability")
			}
			continue
		}
		r.Header.Set(name, value)
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(r)
	if err != nil {
		return nil, errBucketCapabilityInterrupted
	}
	return response, nil
}

func bucketTransferETag(response *http.Response) (string, error) {
	values := response.Header.Values("ETag")
	if len(values) != 1 || values[0] == "" || len(values[0]) > api.MaxObjectWriteETagBytes || !utf8.ValidString(values[0]) || strings.ContainsAny(values[0], "\x00\r\n") {
		return "", errors.New("transfer acknowledgment has no valid ETag; inspect the upload session")
	}
	return values[0], nil
}

var errBucketDownloadDestinationExists = errors.New("destination exists; use --force to replace it")

func downloadBucketFile(ctx context.Context, c bucketTransferClient, o bucketTransferOptions) (bucketTransferResult, error) {
	if o.resumeDownload {
		return resumeBucketDownload(ctx, c, o)
	}
	if _, err := os.Lstat(o.path); err == nil && !o.force {
		return bucketTransferResult{}, errBucketDownloadDestinationExists
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return bucketTransferResult{}, err
	}
	file, err := os.CreateTemp(filepath.Dir(o.path), ".gregale-download-*")
	if err != nil {
		return bucketTransferResult{}, fmt.Errorf("create download file: %w", err)
	}
	defer func() { _ = file.Close(); _ = os.Remove(file.Name()) }()
	var result bucketTransferResult
	if o.parallel != 0 {
		result, err = downloadBucketParts(ctx, c, o, file)
		if objectStorageUnsupported(err) {
			// Parts need the storage service's checksums; nothing was written.
			if !jsonOutput {
				PrintWarn(osStderr, "This bucket's storage does not support parallel downloads; downloading in one stream.")
			}
			result, err = downloadBucketObject(ctx, c, o, file)
		}
	} else {
		result, err = downloadBucketObject(ctx, c, o, file)
	}
	if err != nil {
		return bucketTransferResult{}, err
	}
	if err = file.Sync(); err != nil {
		return bucketTransferResult{}, err
	}
	if err = file.Close(); err != nil {
		return bucketTransferResult{}, err
	}
	if o.parallel != 0 && ctx.Err() != nil {
		return bucketTransferResult{}, ctx.Err()
	}
	if err := publishBucketDownload(file.Name(), o.path, o.force); err != nil {
		return bucketTransferResult{}, err
	}
	result.Key, result.Path, result.Status = o.key, o.path, "completed"
	return result, nil
}

func publishBucketDownload(source, destination string, force bool) error {
	var err error
	if force {
		err = os.Rename(source, destination)
	} else {
		err = os.Link(source, destination)
	}
	if err != nil {
		return fmt.Errorf("publish download file: %w", err)
	}
	return nil
}

func downloadBucketObject(ctx context.Context, c bucketTransferClient, o bucketTransferOptions, file io.Writer) (bucketTransferResult, error) {
	signed, err := c.SignBucketObject(ctx, o.app, o.bucket, api.ObjectSignRequest{Method: http.MethodGet, Key: o.key, VersionID: o.versionID})
	if err != nil {
		return bucketTransferResult{}, err
	}
	response, err := executeBucketCapability(ctx, signed, http.MethodGet, nil, 0)
	if err != nil {
		return bucketTransferResult{}, err
	}
	defer func() { _ = response.Body.Close() }()
	version, err := bucketTransferVersion(response, o.versionID)
	if err != nil {
		return bucketTransferResult{}, err
	}
	n, err := io.Copy(file, response.Body)
	if err != nil || response.ContentLength >= 0 && n != response.ContentLength {
		return bucketTransferResult{}, errors.New("download interrupted; destination preserved")
	}
	return bucketTransferResult{Bytes: n, ETag: response.Header.Get("ETag"), VersionID: version}, nil
}

func cmdUsageObjectStorage(args []string) int {
	if len(args) != 0 {
		// `bucket usage photos` printed only the bare usage line (prod hunt r76).
		if strings.HasPrefix(args[0], "-") {
			PrintUsage(osStderr, "usage: gregale bucket usage", "usage")
		} else {
			printCommandValidation(osStderr, "bucket usage takes no argument (got %q): it reports object storage for the whole account. `gregale bucket list` lists an app's buckets.\n", args[0])
		}
		return 1
	}
	c, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	u, err := c.GetObjectStorageUsage(context.Background())
	if err != nil {
		return printErr("Could not read object storage usage", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(u))
	}
	_, _ = fmt.Fprintf(osStdout, "Object storage observed: %d bytes; reserved keys: %d\nRequests: %d; egress: %d bytes; authorizations: %d\nFresh: %t; billing: %s\n", u.Usage.ObservedBytes, u.Usage.CapacityKeys, u.Usage.RequestCount, u.Usage.EgressBytes, u.Usage.Authorizations, u.Usage.Fresh, u.BillingMode)
	// cost_millicents is the provider's cost, never part of a charge
	// (api.ObjectStorageUsage.Chargeable), and is always unavailable; listing
	// it beside a $0 estimate read as "the charge is unknown" (prod hunt r63).
	var unavailable []string
	for _, m := range u.Usage.UnavailableMeters {
		if m != "cost_millicents" {
			unavailable = append(unavailable, m)
		}
	}
	if len(unavailable) != 0 {
		_, _ = fmt.Fprintf(osStdout, "Unavailable meters (numeric values are unknown): %s\n", strings.Join(unavailable, ", "))
	}
	if u.Charges != nil {
		_, _ = fmt.Fprintf(osStdout, "Estimated charge: %d millicents %s\n", u.Charges.TotalMillicents, u.Charges.Currency)
	}
	return 0
}

func validBucketImmutableVersion(id string) bool {
	u, err := uuid.Parse(id)
	return err == nil && u.String() == id && u.Version() == 4 && u.Variant() == uuid.RFC4122
}

func bucketTransferVersion(response *http.Response, expected string) (string, error) {
	values := response.Header.Values("X-Amz-Version-Id")
	if len(values) == 0 && expected == "" {
		return "", nil
	}
	if len(values) != 1 || values[0] != "null" && !validBucketImmutableVersion(values[0]) || expected != "" && values[0] != expected {
		return "", errors.New("transfer version acknowledgment differs from the selected version")
	}
	return values[0], nil
}
