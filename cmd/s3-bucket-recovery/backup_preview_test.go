package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestBackupDryRunCLI(t *testing.T) {
	const prefix = "reports/"
	const at, before, after = "2026-11-26T01:00:00Z", "2026-11-26T00:00:00Z", "2026-11-26T02:00:00Z"
	const threshold = api.MaxObjectProxiedRequestBytes
	const large = threshold + 1
	cutoff, err := time.Parse(time.RFC3339, at)
	if err != nil {
		t.Fatal(err)
	}
	contents := func(key string, size int64) string {
		return fmt.Sprintf("<Contents><Key>%s</Key><ETag>&quot;etag&quot;</ETag><LastModified>%s</LastModified><Size>%d</Size></Contents>",
			url.QueryEscape(key), before, size)
	}
	version := func(key, id, modified string, size int64) string {
		return fmt.Sprintf("<Version><Key>%s</Key><VersionId>%s</VersionId><ETag>&quot;etag&quot;</ETag><LastModified>%s</LastModified><Size>%d</Size></Version>",
			url.QueryEscape(key), id, modified, size)
	}
	endpoint := serveRecoveryVault(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.Method != http.MethodGet || strings.TrimSuffix(r.URL.Path, "/") != "/source" ||
			!strings.Contains(r.Header.Get("Authorization"), "Credential=preview-reader/") {
			t.Errorf("dry run attempted a non-inventory request: %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/xml")
		switch {
		case q.Has("versioning"):
			_, _ = io.WriteString(w, "<VersioningConfiguration><Status>Enabled</Status></VersioningConfiguration>")
		case q.Has("versions") && q.Get("encoding-type") == "url":
			_, _ = io.WriteString(w, "<ListVersionsResult><IsTruncated>false</IsTruncated><EncodingType>url</EncodingType>")
			p := q.Get("prefix")
			switch p {
			case prefix:
				_, _ = io.WriteString(w, version(p+"large", "new", after, 4)+version(p+"large", "retained", at, large)+
					version(p+"removed", "previous", before, 9))
				_, _ = fmt.Fprintf(w, "<DeleteMarker><Key>%s</Key><VersionId>deleted</VersionId><LastModified>%s</LastModified></DeleteMarker>",
					url.QueryEscape(p+"removed"), at)
			case "ambiguous/":
				_, _ = io.WriteString(w, version(p+"file", "older", at, 1)+version(p+"file", "newer", at, 1))
			case "mutable/":
				_, _ = io.WriteString(w, version(p+"file", "null", at, 1))
			default:
				t.Errorf("unexpected historical inventory query %s", r.URL)
			}
			_, _ = io.WriteString(w, "</ListVersionsResult>")
		case q.Get("list-type") == "2" && q.Get("encoding-type") == "url":
			p, cursor := q.Get("prefix"), q.Get("continuation-token")
			if p == prefix && cursor == "" {
				_, _ = fmt.Fprintf(w, "<ListBucketResult><IsTruncated>true</IsTruncated><EncodingType>url</EncodingType><NextContinuationToken>next</NextContinuationToken>%s</ListBucketResult>",
					contents(p+"a-small", 7))
				return
			}
			_, _ = io.WriteString(w, "<ListBucketResult><IsTruncated>false</IsTruncated><EncodingType>url</EncodingType>")
			switch {
			case p == prefix && cursor == "next":
				_, _ = io.WriteString(w, contents(p+"b-threshold", threshold)+contents(p+"c-large", large))
			case p == "zero/":
				_, _ = io.WriteString(w, contents(p+"file", 0))
			case p == "oversize/":
				_, _ = io.WriteString(w, contents(p+"file", maxSnapshotObjectBytes+1))
			case p == "empty/":
			default:
				t.Errorf("unexpected current inventory query %s", r.URL)
			}
			_, _ = io.WriteString(w, "</ListBucketResult>")
		default:
			t.Errorf("unexpected dry-run request: %s", r.URL)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Setenv("GREGALE_S3_PRIMARY_ACCESS_KEY_ID", "preview-reader")
	t.Setenv("GREGALE_S3_PRIMARY_SECRET_ACCESS_KEY", "preview-secret")
	t.Setenv("GREGALE_S3_PRIMARY_SESSION_TOKEN", "")
	t.Setenv("GREGALE_S3_VAULT_ACCESS_KEY_ID", "")
	t.Setenv("GREGALE_S3_VAULT_SECRET_ACCESS_KEY", "")
	base := []string{"backup", "--dry-run", "--primary-endpoint", endpoint, "--primary-bucket", "source", "--prefix", prefix}
	preview := func(want backupPreviewReport, extra ...string) {
		t.Helper()
		var out bytes.Buffer
		if err := run(t.Context(), slices.Concat(base, extra), &out); err != nil {
			t.Fatalf("dry run: %v", err)
		}
		var got backupPreviewReport
		if err := json.Unmarshal(out.Bytes(), &got); err != nil || got != want {
			t.Fatalf("dry run report %s, want %+v: %v", out.Bytes(), want, err)
		}
	}
	preview(backupPreviewReport{
		DryRun: true, Prefix: prefix, Objects: 3, Bytes: 7 + threshold + large,
		LargestObjectKey: prefix + "c-large", LargestObjectBytes: large, MultipartObjects: 1,
	})
	preview(backupPreviewReport{DryRun: true, Prefix: "empty/"}, "--prefix", "empty/")
	preview(backupPreviewReport{DryRun: true, Prefix: "zero/", Objects: 1, LargestObjectKey: "zero/file"}, "--prefix", "zero/")

	dir := t.TempDir()
	checkpoint, receipt, keyPath := filepath.Join(dir, "backup.db"), filepath.Join(dir, "receipt.json"), filepath.Join(dir, "signing.pem")
	preview(backupPreviewReport{
		DryRun: true, Prefix: prefix, AsOf: cutoff, Objects: 1, Bytes: large,
		LargestObjectKey: prefix + "large", LargestObjectBytes: large, MultipartObjects: 1,
	}, "--as-of", at, "--vault-endpoint", endpoint, "--checkpoint", checkpoint, "--receipt", receipt, "--signing-key", keyPath)
	for _, path := range []string{checkpoint, receipt} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("dry run left an artifact at %s: %v", path, err)
		}
	}

	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--max-objects", "2"}, "inventory exceeds"},
		{[]string{"--as-of", at, "--max-bytes", fmt.Sprint(threshold)}, "inventory exceeds"},
		{[]string{"--prefix", "oversize/", "--max-bytes", fmt.Sprint(2 * maxSnapshotObjectBytes)}, "inventory exceeds"},
		{[]string{"--as-of", at, "--prefix", "ambiguous/"}, "ambiguous history"},
		{[]string{"--as-of", at, "--prefix", "mutable/"}, "mutable null version"},
	} {
		var out bytes.Buffer
		if err := run(t.Context(), slices.Concat(base, tc.args), &out); err == nil ||
			!strings.Contains(err.Error(), tc.want) || out.Len() != 0 {
			t.Fatalf("dry run %v returned %v, output=%q, want %q", tc.args, err, out.Bytes(), tc.want)
		}
	}
}
