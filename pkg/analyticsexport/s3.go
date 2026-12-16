package analyticsexport

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/onebox-faas/faas/pkg/webhookout"
)

// BucketConfig reaches a customer's S3-compatible bucket.
type BucketConfig struct {
	Endpoint, Region, Bucket, Prefix, AccessKeyID, SecretAccessKey string
}

func bucketConfig(config map[string]string, secret string) BucketConfig {
	return BucketConfig{Endpoint: config["endpoint"], Region: config["region"], Bucket: config["bucket"], Prefix: config["prefix"],
		AccessKeyID: config["access_key_id"], SecretAccessKey: secret}
}

// putTimeout bounds one object upload.
const putTimeout = 2 * time.Minute

// putS3 uploads one object through the egress-guarded client: the
// endpoint is customer input, so a dial to a private address is refused.
func putS3(ctx context.Context, hc *http.Client, cfg BucketConfig, key string, body []byte) error {
	if hc == nil {
		guarded := *webhookout.GuardedHTTPClient()
		guarded.Timeout = putTimeout
		hc = &guarded
	}
	region := cfg.Region
	if region == "" {
		region = "auto"
	}
	client := s3.New(s3.Options{
		Region:       region,
		BaseEndpoint: aws.String(cfg.Endpoint),
		UsePathStyle: true,
		HTTPClient:   hc,
		Credentials:  credentials.NewStaticCredentialsProvider(cfg.AccessKeyID, cfg.SecretAccessKey, ""),
	})
	_, err := client.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(cfg.Bucket), Key: aws.String(key),
		Body: bytes.NewReader(body), ContentLength: aws.Int64(int64(len(body))),
		// The file is a .ndjson.gz artifact, not gzip transfer encoding:
		// with Content-Encoding: gzip, proxies and HTTP clients unzip it on
		// download and the customer gets plain NDJSON named .gz.
		ContentType: aws.String("application/gzip")})
	if err != nil {
		return fmt.Errorf("upload %s to bucket %s: %w", key, cfg.Bucket, err)
	}
	return nil
}
