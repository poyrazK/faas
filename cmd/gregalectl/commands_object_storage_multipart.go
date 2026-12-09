package main

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

const operatorMultipartRecoveryPath = "/v1/admin/ops/object-storage/multipart-recovery"

func cmdObjectStorageMultipartRecovery(args []string) int {
	fs := flag.NewFlagSet("multipart-recovery", flag.ContinueOnError)
	fs.SetOutput(osStderr)
	backend := fs.String("backend", "", "storage backend ID")
	limit := fs.Int("limit", api.OperatorMultipartRecoveryDefaultLimit, "maximum rows (1..100)")
	offset := fs.Int("offset", 0, "next offset from the previous page")
	jsonOut := fs.Bool("json", false, "emit structured JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 || !api.ValidOperatorMultipartBackendID(*backend) || *limit < 1 || *limit > api.OperatorMultipartRecoveryMaxLimit ||
		*offset < 0 || *offset > api.OperatorMultipartRecoveryMaxOffset {
		_, _ = fmt.Fprintln(osStderr, "Pass --backend with a valid storage backend ID, --limit from 1 to 100, and a non-negative --offset.")
		return 2
	}
	query := url.Values{"backend": {*backend}, "limit": {strconv.Itoa(*limit)}, "offset": {strconv.Itoa(*offset)}}
	var response api.OperatorMultipartRecoveryResponse
	if err := requestOperatorMultipart(http.MethodGet, operatorMultipartRecoveryPath+"?"+query.Encode(), &response); err != nil {
		_, _ = fmt.Fprintf(osStderr, "Could not inspect multipart recovery: %v\n", err)
		return 1
	}
	if *jsonOut || jsonEnabled() {
		return emitOperatorJSON(response)
	}
	_, _ = fmt.Fprintf(osStdout, "backend=%s uploads=%d\n", response.BackendID, len(response.Items))
	if response.CooldownUntil != nil {
		_, _ = fmt.Fprintf(osStdout, "cooldown_until=%s cooldown_reason=%s\n", response.CooldownUntil.UTC().Format(time.RFC3339Nano), response.CooldownReason)
	}
	for _, item := range response.Items {
		failed := "-"
		if item.FirstFailedAt != nil {
			failed = item.FirstFailedAt.UTC().Format(time.RFC3339Nano)
		}
		_, _ = fmt.Fprintf(osStdout, "%s operation=%s first_failed_at=%s error_code=%s retry_at=%s lease_active=%t bucket_id=%s\n",
			item.UploadID, item.Operation, failed, item.LastErrorCode, item.RetryAt.UTC().Format(time.RFC3339Nano), item.LeaseActive, item.BucketID)
	}
	if response.NextOffset != nil {
		_, _ = fmt.Fprintf(osStdout, "next_offset=%d\n", *response.NextOffset)
	}
	return 0
}

func cmdObjectStorageRetryMultipart(args []string) int {
	fs := flag.NewFlagSet("retry-multipart", flag.ContinueOnError)
	fs.SetOutput(osStderr)
	upload := fs.String("upload-id", "", "Gregale multipart upload UUID")
	operation := fs.String("operation", "", "operation returned by multipart-recovery")
	expected := fs.String("expected-retry-at", "", "retry_at returned by multipart-recovery")
	reason := fs.String("reason", "", "audit reason slug ([a-z0-9_]{1,64})")
	yes := fs.Bool("yes", false, "acknowledge advancing this retry")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	id, idErr := uuid.Parse(*upload)
	retryAt, timeErr := time.Parse(time.RFC3339Nano, *expected)
	cleanReason := strings.TrimSpace(*reason)
	if fs.NArg() != 0 || idErr != nil || id == uuid.Nil || !api.ValidOperatorMultipartRetryOperation(*operation) ||
		timeErr != nil || retryAt.IsZero() || !accountReasonShape.MatchString(cleanReason) || !*yes {
		_, _ = fmt.Fprintln(osStderr, "Pass --upload-id, --operation, --expected-retry-at, --reason, and --yes. Use the operation and timestamp from multipart-recovery.")
		return 2
	}
	query := url.Values{"confirm": {"true"}, "reason": {cleanReason}, "operation": {*operation}, "expected_retry_at": {retryAt.UTC().Format(time.RFC3339Nano)}}
	path := operatorMultipartRecoveryPath + "/" + id.String() + "/retry?" + query.Encode()
	var response api.OperatorMultipartRetryResponse
	if err := requestOperatorMultipart(http.MethodPost, path, &response); err != nil {
		_, _ = fmt.Fprintf(osStderr, "Could not advance multipart retry: %v\n", err)
		return 1
	}
	if jsonEnabled() {
		return emitOperatorJSON(response)
	}
	_, _ = fmt.Fprintf(osStdout, "Scheduled recovery for %s on %s at %s\n",
		response.UploadID, response.BackendID, response.RetryAt.UTC().Format(time.RFC3339Nano))
	return 0
}

func requestOperatorMultipart(method, path string, output any) error {
	session, err := loadOperatorSession()
	if err != nil {
		return err
	}
	return newOperatorHTTPClient(&session).doJSONWithHeaders(context.Background(), method, path, nil, output, method == http.MethodPost, nil, nil)
}
