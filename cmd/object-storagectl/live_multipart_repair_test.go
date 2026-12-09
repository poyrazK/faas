package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectmultipart"
	"github.com/onebox-faas/faas/pkg/objectnode"
)

func TestPrepareScrubRepairBatchFromLivePrimaryMultipart(t *testing.T) {
	f := newRepairFixture(t, nil, false)
	t.Setenv("FAAS_OBJECT_NODE_ACCESS_KEY_ID", replicaRepairTestCredential)
	t.Setenv("FAAS_OBJECT_NODE_SECRET_ACCESS_KEY", replicaRepairTestCredential)
	const bucket, objectKey, objectBody = "test-bucket", "committed", "completed object bytes"
	type partFixture struct {
		upload objectnode.MultipartUpload
		part   objectnode.MultipartPart
		body   string
		path   string
	}
	putPart := func(ctx context.Context, upload objectnode.MultipartUpload, body string) (objectnode.MultipartPart, error) {
		return f.primary.UploadPart(ctx, bucket, upload.Key, upload.ID, 1, strings.NewReader(body), int64(len(body)), objectnode.PutOptions{})
	}
	createPart := func(key, body string) partFixture {
		t.Helper()
		upload, err := f.primary.CreateMultipart(bucket, key, objectnode.MultipartOptions{})
		if err != nil {
			t.Fatal(err)
		}
		part, err := putPart(t.Context(), upload, body)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(f.follower, "multipart", upload.ID, "parts", "1", part.Object.ID+".data")
		return partFixture{upload: upload, part: part, body: body, path: path}
	}
	// Create this session first so the explicit expiry step selects it alone.
	expired := createPart("expire", "part to expire")
	replaced := createPart("replace", strings.Repeat("p", int(api.ObjectNodeReplicationChunkBytes)+513))
	completed := createPart("complete", "part to assemble")
	aborted := createPart("abort", "part to abort")
	object, err := f.primary.Put(t.Context(), bucket, objectKey, strings.NewReader(objectBody), int64(len(objectBody)), objectnode.PutOptions{})
	if err != nil {
		t.Fatal(err)
	}
	objectPath := filepath.Join(f.follower, "buckets", fmt.Sprintf("%x", sha256.Sum256([]byte(bucket))),
		"objects", fmt.Sprintf("%x", sha256.Sum256([]byte(objectKey))), object.ID+".data")
	position := f.catchUp(t, f.follower)

	options := objectnode.DefaultCompactionOptions()
	options.TriggerRecords, options.MinFreeBytes = 1, 0
	for range 20 {
		if _, err := f.primary.CompactStep(t.Context(), options); err != nil {
			t.Fatal(err)
		}
	}
	head, err := f.source.Head(t.Context())
	if err != nil || head.BaseSequence != position.AppliedSequence {
		t.Fatal("primary did not compact through the selected part records", head, err)
	}
	payloads := map[string]string{objectPath: objectBody, expired.path: expired.body, replaced.path: replaced.body,
		completed.path: completed.body, aborted.path: aborted.body}
	for path, body := range payloads {
		if err := os.WriteFile(path, bytes.Repeat([]byte("x"), len(body)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	scrub, err := objectnode.ReplicaScrub(t.Context(), f.follower, objectnode.ReplicaScrubOptions{
		IncludeParts: true, MaxBytes: int64(4 * len(replaced.body)),
	})
	if err != nil || scrub.Status.State != "complete" || scrub.Status.Failures != int64(len(payloads)) {
		t.Fatal(scrub, err)
	}
	page, err := objectnode.ReplicaScrub(t.Context(), f.follower, objectnode.ReplicaScrubOptions{Findings: true, MaxFindings: 10})
	if err != nil || page.Findings == nil || len(page.Findings.Items) != len(payloads) {
		t.Fatal(page, err)
	}
	findings := make(map[string]objectnode.ScrubFindingView)
	for _, item := range page.Findings.Items {
		findings[item.Target.BlobID] = item
	}
	export := filepath.Join(f.dir, "findings.json")
	prepare := func(t *testing.T, endpoint, bundle string, selected ...objectnode.ScrubFindingView) error {
		t.Helper()
		data, err := json.Marshal(selected)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(export, data, 0o600); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		err = run(t.Context(), []string{"prepare-scrub-repair-batch", "--source", endpoint, "--findings-file", export, "--bundle", bundle}, &out)
		if err != nil {
			if _, statErr := os.Lstat(bundle); !errors.Is(statErr, os.ErrNotExist) || out.Len() != 0 {
				t.Fatal("failed preparation published a bundle", statErr, out.String(), err)
			}
		}
		return err
	}
	partFinding, objectFinding := findings[replaced.part.Object.ID], findings[object.ID]
	bundle := filepath.Join(f.dir, "mixed-batch")
	if err := prepare(t, f.endpoint, bundle, partFinding, objectFinding); err != nil {
		t.Fatal(err)
	}
	repair := func(apply bool, wantPart, wantObject string) {
		t.Helper()
		args := []string{"replica-scrub-repair-batch", "--data-dir", f.follower, "--bundle", bundle}
		if apply {
			args = append(args, "--apply")
		}
		var out bytes.Buffer
		err := run(t.Context(), args, &out)
		var report objectnode.ScrubRepairBatchReport
		if decodeErr := json.Unmarshal(out.Bytes(), &report); decodeErr != nil || report.Primary == nil || report.Primary.NodeID != head.NodeID ||
			len(report.Entries) != 2 || report.Entries[0].Status != wantPart || report.Entries[1].Status != wantObject ||
			(err != nil) != (wantPart == "superseded") || report.Passed != (err == nil) {
			t.Fatal(out.String(), err, decodeErr)
		}
	}
	repair(false, "ready", "ready")
	repair(true, "repaired", "repaired")
	repair(true, "already_healthy", "already_healthy")
	for path, expected := range map[string]string{replaced.path: replaced.body, objectPath: objectBody} {
		if data, err := os.ReadFile(path); err != nil || string(data) != expected {
			t.Fatal("repair did not restore the original payload", path, err)
		}
	}

	for _, tc := range []struct {
		name   string
		part   partFixture
		change func(context.Context) error
	}{
		{"replacement", replaced, func(ctx context.Context) error {
			part, err := putPart(ctx, replaced.upload, replaced.body)
			if err == nil && (part.Object.ID == replaced.part.Object.ID || part.Object.SHA256 != replaced.part.Object.SHA256) {
				return errors.New("replacement must reuse the digest with a new blob ID")
			}
			return err
		}},
		{"completion", completed, func(ctx context.Context) error {
			_, err := f.primary.CompleteMultipart(ctx, bucket, completed.upload.Key, completed.upload.ID, objectnode.MultipartCompletion{
				Parts: []objectmultipart.Part{{PartNumber: completed.part.Number, ETag: completed.part.Object.ETag}},
			}, nil)
			return err
		}},
		{"abort", aborted, func(context.Context) error {
			return f.primary.AbortMultipart(bucket, aborted.upload.Key, aborted.upload.ID)
		}},
		{"expiry", expired, func(ctx context.Context) error {
			count, err := f.primary.ExpireMultipart(ctx, expired.upload.ExpiresAt)
			if err == nil && count != 1 {
				return fmt.Errorf("expired %d uploads, want one", count)
			}
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The final range has already been read when the upload changes.
			// Preparation must detect that change in its final catalog check.
			lastOffset := ((tc.part.part.Object.Size - 1) / api.ObjectNodeReplicationChunkBytes) * api.ObjectNodeReplicationChunkBytes
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				response := httptest.NewRecorder()
				f.handler.ServeHTTP(response, r)
				if response.Code == http.StatusOK && response.Header().Get("X-Gregale-Replication-Offset") == strconv.FormatInt(lastOffset, 10) &&
					response.Header().Get("X-Gregale-Replication-Sha256") == tc.part.part.Object.SHA256 {
					if err := tc.change(r.Context()); err != nil {
						t.Error("changing the primary upload", err)
						http.Error(w, "test mutation failed", http.StatusInternalServerError)
						return
					}
				}
				for name, values := range response.Header() {
					w.Header()[name] = values
				}
				w.WriteHeader(response.Code)
				_, _ = w.Write(response.Body.Bytes())
			}))
			defer server.Close()
			err := prepare(t, server.URL, filepath.Join(f.dir, tc.name+"-bundle"), findings[tc.part.part.Object.ID])
			if !errors.Is(err, objectnode.ErrPrecondition) || !strings.Contains(err.Error(), "recheck source catalog") {
				t.Fatal("prepared a bundle after the primary upload changed", err)
			}
		})
	}
	f.catchUp(t, f.follower)
	repair(true, "superseded", "already_healthy")
	if _, err := os.Lstat(replaced.path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("repair recreated the retired part", err)
	}
	report, err := objectnode.ReplicaPreflightWithOptions(t.Context(), f.follower, f.source, objectnode.ReplicaPreflightOptions{VerifyData: true})
	if err != nil || report.Verification == nil || report.Verification.State != "verified" {
		t.Fatal(report, err)
	}
}
