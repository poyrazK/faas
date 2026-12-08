package bindingprobe

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"net/http"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectreadprobe"
)

// ObjectStorageRead verifies one object using the selected injected binding.
func ObjectStorageRead(ctx context.Context, spec objectreadprobe.Spec, getenv func(string) string) api.ObjectStorageReadProbeReport {
	report := api.ObjectStorageReadProbeReport{Prefix: spec.Prefix}
	endpoint, region, bucket := getenv(spec.Prefix+"_ENDPOINT"), getenv(spec.Prefix+"_REGION"), getenv(spec.Prefix+"_BUCKET")
	access, secret := getenv(spec.Prefix+"_ACCESS_KEY_ID"), getenv(spec.Prefix+"_SECRET_ACCESS_KEY")
	if access == "" || secret == "" || endpoint == "" || region == "" || bucket == "" || getenv(spec.Prefix+"_ADDRESSING_STYLE") != "path" {
		report.Code = "binding_unavailable"
		return report
	}
	if !spec.MatchesDestination(endpoint, region, bucket) {
		report.Code = "wrong_bucket"
		return report
	}
	probeContext, cancel := context.WithTimeout(ctx, objectStorageTimeout)
	defer cancel()
	transport := http.DefaultTransport.(*http.Transport).Clone()
	defer transport.CloseIdleConnections()
	transport.DisableCompression = true
	observation := &objectStorageTransport{base: transport}
	client := objectStorageProbeClient(endpoint, region, access, secret, observation)
	return readRestoredObject(probeContext, client, observation, spec, report)
}

func readRestoredObject(ctx context.Context, client *s3.Client, observation *objectStorageTransport, spec objectreadprobe.Spec, report api.ObjectStorageReadProbeReport) api.ObjectStorageReadProbeReport {
	var output *s3.GetObjectOutput
	var err error
	for attempt := 0; attempt < objectStorageReadAttempts && (attempt == 0 || observation.status == 0 && ctx.Err() == nil); attempt++ {
		output, err = client.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(spec.Bucket), Key: aws.String(spec.Key)})
	}
	if output != nil && output.Body != nil {
		defer func() { _ = output.Body.Close() }()
	}
	switch observation.status {
	case http.StatusUnauthorized, http.StatusForbidden:
		report.Code = "access_denied"
		return report
	case http.StatusNotFound:
		report.Code = "object_missing"
		return report
	case 0:
		report.Code = "connection_failed"
		return report
	}
	if err != nil || observation.status != http.StatusOK || output == nil || output.Body == nil || output.ContentRange != nil {
		report.Code = "read_failed"
		return report
	}
	if aws.ToInt64(output.ContentLength) > objectreadprobe.MaxBytes {
		report.Code = "object_too_large"
		return report
	}
	digest := sha256.New()
	size, err := io.Copy(digest, io.LimitReader(output.Body, objectreadprobe.MaxBytes+1))
	var limitErr *http.MaxBytesError
	switch {
	case size > objectreadprobe.MaxBytes || errors.As(err, &limitErr):
		report.Code = "object_too_large"
	case err != nil || output.ContentLength != nil && size != *output.ContentLength:
		report.Code = "read_failed"
	default:
		report.Bytes = size
		if base64.StdEncoding.EncodeToString(digest.Sum(nil)) != spec.SHA256 {
			report.Code = "checksum_mismatch"
			return report
		}
		report.Code, report.Passed, report.SHA256 = "verified", true, spec.SHA256
	}
	return report
}
