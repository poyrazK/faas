package objectstorage

import (
	"context"
	"net/http"

	awsmiddleware "github.com/aws/aws-sdk-go-v2/aws/middleware"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go/middleware"
	smithyhttp "github.com/aws/smithy-go/transport/http"
)

type expectedPutSHA256Key struct{}

func WithExpectedPutSHA256(ctx context.Context, checksum string) context.Context {
	if checksum == "" {
		return ctx
	}
	return context.WithValue(ctx, expectedPutSHA256Key{}, checksum)
}

func expectedPutSHA256(ctx context.Context) string {
	value, _ := ctx.Value(expectedPutSHA256Key{}).(string)
	return value
}

func putChecksumMode(ctx context.Context) types.ChecksumMode {
	if expectedPutSHA256(ctx) != "" {
		return types.ChecksumModeEnabled
	}
	return ""
}

// VerifyObjectPutSHA256 requires native full-object proof for a checksummed PUT.
func VerifyObjectPutSHA256(headers http.Header, expected string) (string, error) {
	if expected == "" {
		return "", nil
	}
	if len(headers.Values("X-Amz-Checksum-Sha256")) != 1 || headers.Get("X-Amz-Checksum-Sha256") != expected {
		return "", ErrUnavailable
	}
	if values := headers.Values("X-Amz-Checksum-Type"); len(values) > 0 && (len(values) != 1 || values[0] != "FULL_OBJECT") {
		return "", ErrUnavailable
	}
	return expected, nil
}

func trackedPutSHA256(ctx context.Context, metadata middleware.Metadata) (string, error) {
	expected := expectedPutSHA256(ctx)
	if expected == "" {
		return "", nil
	}
	raw, ok := awsmiddleware.GetRawResponse(metadata).(*smithyhttp.Response)
	if !ok || raw == nil || raw.Response == nil {
		return "", ErrUnavailable
	}
	return VerifyObjectPutSHA256(raw.Header, expected)
}
