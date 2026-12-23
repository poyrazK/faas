// Package s3backup writes verified backup payloads to an independent S3 bucket.
package s3backup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
)

const (
	preferredPartBytes int64 = 16 << 20
	maxPartBytes       int64 = 5 << 30
	maxParts           int64 = 10000
)

var (
	bucketName = regexp.MustCompile("^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$")
	regionName = regexp.MustCompile("^[a-z0-9][a-z0-9-]{0,62}$")
	ErrMissing = errors.New("backup object is missing")
)

type Target struct {
	client *s3.Client
	bucket string
}

func NewTarget(endpoint, region, bucket, accessKey, secretKey, sessionToken string) (*Target, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		u.Opaque != "" || u.RawPath != "" || (u.Path != "" && u.Path != "/") ||
		u.ForceQuery || u.RawQuery != "" || strings.Contains(endpoint, "#") {
		return nil, errors.New("--endpoint must be an HTTPS S3 origin without a path, credentials, query or fragment")
	}
	if !bucketName.MatchString(bucket) || strings.Contains(bucket, "..") || !regionName.MatchString(region) {
		return nil, errors.New("invalid destination bucket name or signing region")
	}
	if accessKey == "" || secretKey == "" {
		return nil, errors.New("set GREGALE_BACKUP_ACCESS_KEY_ID and GREGALE_BACKUP_SECRET_ACCESS_KEY for the backup destination")
	}
	httpClient := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	client := s3.New(s3.Options{
		Region:                     region,
		BaseEndpoint:               aws.String(strings.TrimSuffix(endpoint, "/")),
		UsePathStyle:               true,
		Credentials:                credentials.NewStaticCredentialsProvider(accessKey, secretKey, sessionToken),
		HTTPClient:                 httpClient,
		RetryMaxAttempts:           1,
		RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired,
		ResponseChecksumValidation: aws.ResponseChecksumValidationWhenRequired,
	})
	return &Target{client: client, bucket: bucket}, nil
}

func (t *Target) Open(ctx context.Context, key string) (io.ReadCloser, error) {
	body, _, err := t.OpenWithETag(ctx, key)
	return body, err
}

func (t *Target) OpenWithETag(ctx context.Context, key string) (io.ReadCloser, string, error) {
	out, err := t.get(ctx, key, "")
	if err != nil {
		return nil, "", err
	}
	return out.Body, aws.ToString(out.ETag), nil
}

// ValidVersionID accepts an opaque, immutable provider version ID.
func ValidVersionID(id string) bool {
	return id != "" && id != "null" && len(id) <= 1024 && utf8.ValidString(id) &&
		strings.IndexFunc(id, unicode.IsControl) < 0
}

func (t *Target) RequireVersioned(ctx context.Context) error {
	out, err := t.client.GetBucketVersioning(ctx, &s3.GetBucketVersioningInput{Bucket: &t.bucket})
	if err != nil {
		return fmt.Errorf("read backup destination versioning: %w", err)
	}
	if out.Status != types.BucketVersioningStatusEnabled {
		return errors.New("backup destination must have bucket versioning enabled")
	}
	return nil
}

func (t *Target) OpenVersion(ctx context.Context, key, version string) (io.ReadCloser, error) {
	if !ValidVersionID(version) {
		return nil, errors.New("invalid backup object version ID")
	}
	body, _, err := t.openVersion(ctx, key, version)
	return body, err
}

func (t *Target) OpenCurrentVersion(ctx context.Context, key string) (io.ReadCloser, string, error) {
	return t.openVersion(ctx, key, "")
}

func (t *Target) openVersion(ctx context.Context, key, want string) (io.ReadCloser, string, error) {
	out, err := t.get(ctx, key, want)
	if err != nil {
		return nil, "", err
	}
	version := aws.ToString(out.VersionId)
	if aws.ToBool(out.DeleteMarker) || !ValidVersionID(version) || want != "" && version != want {
		_ = out.Body.Close()
		return nil, "", errors.New("destination did not return the requested immutable backup version")
	}
	return out.Body, version, nil
}

func (t *Target) get(ctx context.Context, key, version string) (*s3.GetObjectOutput, error) {
	input := &s3.GetObjectInput{Bucket: &t.bucket, Key: &key}
	if version != "" {
		input.VersionId = &version
	}
	return t.getObject(ctx, input)
}

func (t *Target) getObject(ctx context.Context, input *s3.GetObjectInput) (*s3.GetObjectOutput, error) {
	out, err := t.client.GetObject(ctx, input)
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.ErrorCode() {
		case "NoSuchKey", "NotFound", "NoSuchVersion":
			return nil, ErrMissing
		}
	}
	if err != nil {
		return nil, err
	}
	if out.Body == nil {
		return nil, errors.New("destination returned no backup object body")
	}
	return out, nil
}

// Put commits a new key atomically. If a response is lost, callers read the
// key back and verify the expected bytes before accepting the write.
func (t *Target) Put(ctx context.Context, key string, content io.Reader, size int64) error {
	_, err := t.PutVersion(ctx, key, content, size)
	return err
}

func (t *Target) PutVersion(ctx context.Context, key string, content io.Reader, size int64) (string, error) {
	version, err := t.put(ctx, key, content, size, nil, aws.String("*"))
	return version, conditionalRequestError(err)
}

// Replace changes a mutable record only if it still has the observed ETag.
func (t *Target) Replace(ctx context.Context, key, etag string, content io.Reader, size int64) error {
	if !ValidExactETag(etag) {
		return errors.New("destination did not provide a usable ETag for conditional backup record update")
	}
	_, err := t.put(ctx, key, content, size, &etag, nil)
	return conditionalRequestError(err)
}

func (t *Target) put(ctx context.Context, key string, content io.Reader, size int64, match, noneMatch *string) (string, error) {
	out, err := t.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket: &t.bucket, Key: &key, Body: content, ContentLength: &size, IfMatch: match, IfNoneMatch: noneMatch,
	})
	if err != nil {
		return "", err
	}
	return aws.ToString(out.VersionId), nil
}

// Upload spools at most one part at a time. The source must finish verifying
// the entire stream and persist its digest before the object is committed.
func (t *Target) Upload(ctx context.Context, key, spoolDir string, size int64, source func(io.Writer) error) error {
	_, err := t.UploadVersion(ctx, key, spoolDir, size, source)
	return err
}

// UploadVersion returns the version ID reported by the object commit, if supplied.
func (t *Target) UploadVersion(ctx context.Context, key, spoolDir string, size int64, source func(io.Writer) error) (string, error) {
	if size < 0 || size > maxPartBytes*maxParts {
		return "", errors.New("backup object size exceeds multipart limits")
	}
	partSize := max(preferredPartBytes, (size+maxParts-1)/maxParts)
	file, err := os.CreateTemp(spoolDir, ".backup-part-*")
	if err != nil {
		return "", fmt.Errorf("create backup spool: %w", err)
	}
	defer func() { _ = file.Close(); _ = os.Remove(file.Name()) }()
	if size <= partSize {
		if err := source(file); err != nil {
			return "", err
		}
		info, err := file.Stat()
		if err != nil {
			return "", err
		}
		if info.Size() != size {
			return "", errors.New("backup source supplied an unexpected size")
		}
		return t.PutVersion(ctx, key, io.NewSectionReader(file, 0, size), size)
	}
	upload, err := t.client.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{Bucket: &t.bucket, Key: &key})
	if err != nil {
		return "", err
	}
	id := aws.ToString(upload.UploadId)
	if id == "" {
		return "", errors.New("destination returned an empty multipart upload ID")
	}
	writer := multipartSpool{ctx: ctx, target: t, key: key, id: id, file: file, partSize: partSize, remaining: size}
	committed := false
	defer func() {
		if committed {
			return
		}
		abortCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		_, _ = t.client.AbortMultipartUpload(abortCtx, &s3.AbortMultipartUploadInput{
			Bucket: &t.bucket, Key: &key, UploadId: &id,
		})
	}()
	sourceErr := source(&writer)
	if writer.err != nil {
		return "", writer.err
	}
	if sourceErr != nil {
		return "", sourceErr
	}
	if writer.remaining != 0 {
		return "", errors.New("backup source supplied an unexpected size")
	}
	if writer.buffered != 0 {
		if err := writer.flush(); err != nil {
			return "", err
		}
	}
	out, err := t.client.CompleteMultipartUpload(ctx, &s3.CompleteMultipartUploadInput{
		Bucket: &t.bucket, Key: &key, UploadId: &id, IfNoneMatch: aws.String("*"),
		MultipartUpload: &types.CompletedMultipartUpload{Parts: writer.parts},
	})
	if err != nil {
		return "", err
	}
	committed = true
	return aws.ToString(out.VersionId), nil
}

type multipartSpool struct {
	ctx                           context.Context
	target                        *Target
	key, id                       string
	file                          *os.File
	partSize, buffered, remaining int64
	parts                         []types.CompletedPart
	partNumber                    int32
	err                           error
}

func (w *multipartSpool) Write(p []byte) (int, error) {
	if w.err != nil {
		return 0, w.err
	}
	if int64(len(p)) > w.remaining {
		w.err = errors.New("backup source exceeded its planned size")
		return 0, w.err
	}
	written := 0
	for len(p) > 0 {
		next := min(int64(len(p)), w.partSize-w.buffered)
		n, err := w.file.Write(p[:next])
		written += n
		w.buffered += int64(n)
		w.remaining -= int64(n)
		if err == nil && w.buffered == w.partSize {
			err = w.flush()
		}
		if err != nil {
			w.err = err
			return written, err
		}
		p = p[n:]
	}
	return written, nil
}

func (w *multipartSpool) flush() error {
	w.partNumber++
	number := w.partNumber
	part, err := w.target.client.UploadPart(w.ctx, &s3.UploadPartInput{
		Bucket: &w.target.bucket, Key: &w.key, UploadId: &w.id, PartNumber: &number,
		Body: io.NewSectionReader(w.file, 0, w.buffered), ContentLength: &w.buffered,
	})
	if err != nil {
		return fmt.Errorf("upload backup part %d: %w", number, err)
	}
	if aws.ToString(part.ETag) == "" {
		return errors.New("destination returned an empty backup part ETag")
	}
	w.parts = append(w.parts, types.CompletedPart{PartNumber: &number, ETag: part.ETag})
	if err := w.file.Truncate(0); err != nil {
		return err
	}
	if _, err := w.file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	w.buffered = 0
	return nil
}
