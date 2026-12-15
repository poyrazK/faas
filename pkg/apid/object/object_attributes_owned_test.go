package object

import (
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectnode"
	"github.com/onebox-faas/faas/pkg/s3gateway"
)

func TestOwnedObjectAttributesAfterMixedMultipartCopy(t *testing.T) {
	ctx := t.Context()
	dir := filepath.Join(t.TempDir(), "node")
	var handler atomic.Pointer[s3gateway.DiskHandler]
	openNode := func() *objectnode.Store {
		t.Helper()
		node, err := objectnode.Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = node.Close() })
		native, err := s3gateway.NewDiskHandler(s3gateway.DiskConfig{
			Store: node, AccessKeyID: "node-key", SecretAccessKey: "node-secret", Region: "us-east-1", MinFreeBytes: 1,
		})
		if err != nil {
			t.Fatal(err)
		}
		handler.Store(native)
		return node
	}
	node := openNode()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler.Load().ServeHTTP(w, r)
	}))
	t.Cleanup(upstream.Close)
	store, registry, destination, subject := receiptRecoveryFixture(t, upstream.URL, 3*api.MinMultipartPartBytes)
	const sourcePhysical, sourceKey = "physical-source", "object/source"
	sourceBytes := "ABCDE" + strings.Repeat("s", int(api.MinMultipartPartBytes))
	for _, bucket := range []string{destination.PhysicalName, sourcePhysical} {
		if err := node.CreateBucket(bucket); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := node.Put(ctx, sourcePhysical, sourceKey, strings.NewReader(sourceBytes), int64(len(sourceBytes)), objectnode.PutOptions{}); err != nil {
		t.Fatal(err)
	}
	backend, err := registry.Resolve(destination.BackendID, destination.BackendFingerprint)
	if err != nil {
		t.Fatal(err)
	}
	source := receiptRecoveryBucket(t, store, backend, destination.AccountID, destination.AppID, "source", sourcePhysical)
	if _, err := store.SetObjectS3CopySource(ctx, destination.AccountID, destination.ID, subject, source.ID, "object/"); err != nil {
		t.Fatal(err)
	}
	gateway := httptest.NewUnstartedServer(nil)
	gateway.Config.Handler, err = s3gateway.New(s3gateway.Config{
		Registry: registry, Store: store, RequestMetrics: store, Host: gateway.Listener.Addr().String(),
		Region: "us-east-1", SpoolDir: t.TempDir(), MinSpoolFreeBytes: 1,
		OpenSecret: func([]byte) (string, error) { return "customer-secret", nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	gateway.Start()
	t.Cleanup(gateway.Close)
	client := s3.New(s3.Options{
		Region: "us-east-1", BaseEndpoint: aws.String(gateway.URL), UsePathStyle: true, RetryMaxAttempts: 1,
		RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired,
		Credentials:                credentials.NewStaticCredentialsProvider("GREGreceiptcustomer", "customer-secret", ""),
	})
	bucket, key := aws.String("assets"), aws.String("object/key")
	created, err := client.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{
		Bucket: bucket, Key: key, ChecksumAlgorithm: types.ChecksumAlgorithmSha256, ChecksumType: types.ChecksumTypeComposite,
	})
	if err != nil {
		t.Fatal(err)
	}
	uploadedBody := strings.Repeat("x", int(api.MinMultipartPartBytes))
	uploadedSum := sha256.Sum256([]byte(uploadedBody))
	copiedSum := sha256.Sum256([]byte(sourceBytes[1:4]))
	checksum1, checksum2 := base64.StdEncoding.EncodeToString(uploadedSum[:]), base64.StdEncoding.EncodeToString(copiedSum[:])
	uploaded, err := client.UploadPart(ctx, &s3.UploadPartInput{
		Bucket: bucket, Key: key, UploadId: created.UploadId, PartNumber: aws.Int32(1),
		Body: strings.NewReader(uploadedBody), ChecksumSHA256: &checksum1,
	})
	if err != nil {
		t.Fatal(err)
	}
	copied, err := client.UploadPartCopy(ctx, &s3.UploadPartCopyInput{
		Bucket: bucket, Key: key, UploadId: created.UploadId, PartNumber: aws.Int32(2),
		CopySource: aws.String(source.ID + "/" + sourceKey), CopySourceRange: aws.String("bytes=1-3"),
	})
	if err != nil {
		t.Fatal(err)
	}
	complete, err := client.CompleteMultipartUpload(ctx, &s3.CompleteMultipartUploadInput{
		Bucket: bucket, Key: key, UploadId: created.UploadId,
		MultipartUpload: &types.CompletedMultipartUpload{Parts: []types.CompletedPart{
			{PartNumber: aws.Int32(1), ETag: uploaded.ETag, ChecksumSHA256: &checksum1},
			{PartNumber: aws.Int32(2), ETag: copied.CopyPartResult.ETag, ChecksumSHA256: &checksum2},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	usage, err := node.Usage(ctx)
	if err != nil || usage.MultipartParts != 0 || usage.MultipartBytes != 0 {
		t.Fatal("completion left staged parts", usage, err)
	}
	input := &s3.GetObjectAttributesInput{
		Bucket: bucket, Key: key, MaxParts: aws.Int32(1),
		ObjectAttributes: []types.ObjectAttributes{types.ObjectAttributesEtag, types.ObjectAttributesChecksum,
			types.ObjectAttributesObjectSize, types.ObjectAttributesObjectParts, types.ObjectAttributesStorageClass},
	}
	first, err := client.GetObjectAttributes(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	if aws.ToString(first.ETag) != aws.ToString(complete.ETag) || aws.ToInt64(first.ObjectSize) != api.MinMultipartPartBytes+3 ||
		first.LastModified == nil || first.StorageClass != types.StorageClassStandard || first.VersionId != nil ||
		first.Checksum == nil || first.Checksum.ChecksumType != types.ChecksumTypeComposite ||
		aws.ToString(first.Checksum.ChecksumSHA256) != aws.ToString(complete.ChecksumSHA256) || aws.ToString(complete.ChecksumSHA256) == "" {
		t.Fatal("wrong object attributes", first, complete)
	}
	page := first.ObjectParts
	if page == nil || aws.ToInt32(page.TotalPartsCount) != 2 || !aws.ToBool(page.IsTruncated) || aws.ToString(page.NextPartNumberMarker) != "1" {
		t.Fatal("wrong first page", page)
	}
	checkOwnedAttributePart(t, page.Parts, 1, api.MinMultipartPartBytes, checksum1)
	if err := node.Close(); err != nil {
		t.Fatal(err)
	}
	openNode()

	input.ObjectAttributes = []types.ObjectAttributes{types.ObjectAttributesObjectParts}
	input.PartNumberMarker = page.NextPartNumberMarker
	second, err := client.GetObjectAttributes(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	page = second.ObjectParts
	if second.ETag != nil || second.Checksum != nil || second.ObjectSize != nil || second.StorageClass != "" ||
		page == nil || aws.ToInt32(page.TotalPartsCount) != 2 || aws.ToString(page.PartNumberMarker) != "1" ||
		aws.ToBool(page.IsTruncated) || page.NextPartNumberMarker != nil {
		t.Fatal("wrong attributes after restart", second)
	}
	checkOwnedAttributePart(t, page.Parts, 2, 3, checksum2)
	checkOwnedPartRead(t, client, bucket, key, complete.ETag, 1, 0, api.MinMultipartPartBytes+3, uploadedBody, checksum1)
	checkOwnedPartRead(t, client, bucket, key, complete.ETag, 2, api.MinMultipartPartBytes, api.MinMultipartPartBytes+3, sourceBytes[1:4], checksum2)
	_, err = client.GetObject(ctx, &s3.GetObjectInput{Bucket: bucket, Key: key, PartNumber: aws.Int32(3)})
	checkOwnedPartReadError(t, err, http.StatusRequestedRangeNotSatisfiable, "InvalidPartNumber")
	_, err = client.GetObject(ctx, &s3.GetObjectInput{Bucket: bucket, Key: key, PartNumber: aws.Int32(1), Range: aws.String("bytes=0-1")})
	checkOwnedPartReadError(t, err, http.StatusBadRequest, "InvalidRequest")

	input.PartNumberMarker = aws.String("2")
	beyond, err := client.GetObjectAttributes(ctx, input)
	if err != nil || beyond.ObjectParts == nil || len(beyond.ObjectParts.Parts) != 0 || aws.ToBool(beyond.ObjectParts.IsTruncated) {
		t.Fatal("wrong page beyond the last part", beyond, err)
	}

	if _, err := client.PutObject(ctx, &s3.PutObjectInput{Bucket: bucket, Key: key, Body: strings.NewReader("replacement")}); err != nil {
		t.Fatal(err)
	}
	input.ObjectAttributes = append(input.ObjectAttributes, types.ObjectAttributesObjectSize)
	input.PartNumberMarker = nil
	replaced, err := client.GetObjectAttributes(ctx, input)
	if err != nil || replaced.ObjectParts != nil || aws.ToInt64(replaced.ObjectSize) != int64(len("replacement")) {
		t.Fatal("replacement exposed the previous object's parts", replaced, err)
	}
	_, err = client.GetObject(ctx, &s3.GetObjectInput{Bucket: bucket, Key: key, PartNumber: aws.Int32(2), IfMatch: complete.ETag})
	checkOwnedPartReadError(t, err, http.StatusPreconditionFailed, "")
	_, err = client.GetObject(ctx, &s3.GetObjectInput{Bucket: bucket, Key: key, PartNumber: aws.Int32(2)})
	checkOwnedPartReadError(t, err, http.StatusRequestedRangeNotSatisfiable, "InvalidPartNumber")
	single, err := client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: bucket, Key: key, PartNumber: aws.Int32(1)})
	if err != nil || aws.ToInt64(single.ContentLength) != int64(len("replacement")) || single.PartsCount != nil {
		t.Fatal("single-PUT object part 1 returned the wrong metadata", single, err)
	}
}

func checkOwnedPartRead(t *testing.T, client *s3.Client, bucket, key, etag *string, number int32, offset, total int64, content, checksum string) {
	t.Helper()
	size := int64(len(content))
	contentRange := fmt.Sprintf("bytes %d-%d/%d", offset, offset+size-1, total)
	out, err := client.GetObject(t.Context(), &s3.GetObjectInput{
		Bucket: bucket, Key: key, IfMatch: etag, PartNumber: &number, ChecksumMode: types.ChecksumModeEnabled,
	})
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(out.Body)
	_ = out.Body.Close()
	if err != nil || string(body) != content || aws.ToInt64(out.ContentLength) != size ||
		aws.ToInt32(out.PartsCount) != 2 || aws.ToString(out.ContentRange) != contentRange ||
		aws.ToString(out.ETag) != aws.ToString(etag) || aws.ToString(out.ChecksumSHA256) != checksum {
		t.Fatal("incorrect GET part response", out, len(body), err)
	}

	head, err := client.HeadObject(t.Context(), &s3.HeadObjectInput{
		Bucket: bucket, Key: key, IfMatch: etag, PartNumber: &number, ChecksumMode: types.ChecksumModeEnabled,
	})
	if err != nil || aws.ToInt64(head.ContentLength) != size || aws.ToInt32(head.PartsCount) != 2 ||
		aws.ToString(head.ContentRange) != contentRange || aws.ToString(head.ETag) != aws.ToString(etag) ||
		aws.ToString(head.ChecksumSHA256) != checksum {
		t.Fatal("incorrect HEAD part response", head, err)
	}
}

func checkOwnedPartReadError(t *testing.T, err error, status int, code string) {
	t.Helper()
	var response interface{ HTTPStatusCode() int }
	var apiErr smithy.APIError
	if !errors.As(err, &response) || response.HTTPStatusCode() != status ||
		code != "" && (!errors.As(err, &apiErr) || apiErr.ErrorCode() != code) {
		t.Fatalf("expected HTTP %d %s, got %v", status, code, err)
	}
}

func checkOwnedAttributePart(t *testing.T, parts []types.ObjectPart, number int32, size int64, checksum string) {
	t.Helper()
	if len(parts) != 1 || aws.ToInt32(parts[0].PartNumber) != number || aws.ToInt64(parts[0].Size) != size ||
		aws.ToString(parts[0].ChecksumSHA256) != checksum {
		t.Fatalf("unexpected part on page: %+v", parts)
	}
}
