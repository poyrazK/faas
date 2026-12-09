package main

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

func TestBackupCheckpointRecoversLostAcknowledgments(t *testing.T) {
	t.Run("unsigned", func(t *testing.T) {
		testBackupCheckpointRecoversLostAcknowledgments(t, nil, "", "")
	})
	t.Run("signed", func(t *testing.T) {
		private, signingPath, _ := writeSnapshotTestKeys(t)
		_, wrongPath, _ := writeSnapshotTestKeys(t)
		testBackupCheckpointRecoversLostAcknowledgments(t, private.Public().(ed25519.PublicKey), signingPath, wrongPath)
	})
}

func testBackupCheckpointRecoversLostAcknowledgments(t *testing.T, trustedKey ed25519.PublicKey, signingPath, wrongPath string) {
	t.Helper()
	const first, last, body, wrongBody = "a-first", "z-last", "data", "oops"
	const originalETag = `"source"`
	var mu sync.Mutex
	sourceETag := originalETag
	sourceLists := 0
	loseObjectAck, loseManifestAck := true, true
	rejectManifest := signingPath != ""
	var rejectedManifest []byte
	vaultObjects := make(map[string]fixtureObject)
	puts, reads := make(map[string]int), make(map[string]int)
	s3Error := func(w http.ResponseWriter, status int, code string) {
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(status)
		_, _ = fmt.Fprintf(w, "<Error><Code>%s</Code></Error>", code)
	}
	primaryEndpoint, vaultEndpoint := serveRecoveryBuckets(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if strings.HasPrefix(r.URL.Path, "/source/") || r.URL.Path == "/source" {
			if r.Method != http.MethodGet || !strings.Contains(r.Header.Get("Authorization"), "Credential=fixture-primary-writer/") {
				t.Errorf("unexpected source request %s %s", r.Method, r.URL)
				w.WriteHeader(http.StatusForbidden)
				return
			}
			if r.URL.Query().Get("list-type") == "2" {
				sourceLists++
				_, _ = io.WriteString(w, "<ListBucketResult><IsTruncated>false</IsTruncated><EncodingType>url</EncodingType>")
				for _, key := range []string{first, last} {
					_, _ = fmt.Fprintf(w, "<Contents><Key>%s</Key><ETag>%s</ETag><Size>%d</Size><LastModified>2026-11-26T00:00:00Z</LastModified></Contents>",
						key, sourceETag, len(body))
				}
				_, _ = io.WriteString(w, "</ListBucketResult>")
				return
			}
			if r.Header.Get("If-Match") != sourceETag {
				t.Errorf("source read lacks the inventoried ETag for %s", r.URL.Path)
				s3Error(w, http.StatusPreconditionFailed, "PreconditionFailed")
				return
			}
			w.Header().Set("ETag", sourceETag)
			w.Header().Set("Content-Type", "text/plain")
			_, _ = io.WriteString(w, body)
			return
		}
		key, inVault := strings.CutPrefix(r.URL.Path, "/vault/")
		if !inVault || !strings.HasPrefix(key, snapshotPrefix) ||
			!strings.Contains(r.Header.Get("Authorization"), "Credential=fixture-vault-reader/") {
			t.Errorf("unexpected vault request %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusForbidden)
			return
		}
		switch r.Method {
		case http.MethodGet:
			reads[key]++
			object, exists := vaultObjects[key]
			if !exists {
				s3Error(w, http.StatusNotFound, "NoSuchKey")
				return
			}
			w.Header().Set("Content-Type", object.headers.Get("Content-Type"))
			w.Header().Set("X-Amz-Server-Side-Encryption", "AES256")
			_, _ = w.Write(object.body)
		case http.MethodPut:
			puts[key]++
			payload, err := io.ReadAll(r.Body)
			if err != nil || r.Header.Get("If-None-Match") != "*" ||
				r.Header.Get("X-Amz-Server-Side-Encryption") != "AES256" ||
				r.Header.Get("X-Amz-Checksum-Sha256") != digest(payload) {
				t.Errorf("vault write must be checksummed, encrypted and create-only: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if _, exists := vaultObjects[key]; exists {
				s3Error(w, http.StatusPreconditionFailed, "PreconditionFailed")
				return
			}
			publishing := strings.HasSuffix(key, "/manifest.json")
			if publishing && rejectManifest {
				rejectedManifest = payload
				rejectManifest = false
				s3Error(w, http.StatusInternalServerError, "InternalError")
				return
			}
			vaultObjects[key] = fixtureObject{body: payload, headers: r.Header.Clone()}
			if publishing && loseManifestAck || !publishing && loseObjectAck {
				if publishing {
					loseManifestAck = false
				} else {
					loseObjectAck = false
				}
				s3Error(w, http.StatusInternalServerError, "InternalError")
			}
		default:
			t.Errorf("unexpected vault method %s", r.Method)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))

	dir := t.TempDir()
	path, receiptPath := filepath.Join(dir, "backup.db"), filepath.Join(dir, "receipt.json")
	args := []string{
		"backup", "--checkpoint", path, "--primary-endpoint", primaryEndpoint, "--primary-bucket", "source",
		"--vault-endpoint", vaultEndpoint, "--vault-region", "us-east-1", "--vault-bucket", "vault", "--receipt", receiptPath,
	}
	unsignedArgs := slices.Clone(args)
	if signingPath != "" {
		args = append(args, "--signing-key", signingPath)
	}
	var out bytes.Buffer
	if err := run(t.Context(), args, &out); err == nil || !strings.Contains(err.Error(), "copy object 1 to vault") {
		t.Fatalf("expected lost first write acknowledgment, got %v", err)
	}
	args = append(args, "--workers", "2")
	scope := snapshotBucketScope(bucket{primaryEndpoint, "us-east-1", "source"}, bucket{vaultEndpoint, "us-east-1", "vault"})
	checkpoint, err := openBackupCheckpoint(path, scope)
	if err != nil {
		t.Fatal(err)
	}
	id := checkpoint.state.SnapshotID
	if !validSnapshotID(id) || len(checkpoint.state.Inventory) != 2 ||
		checkpoint.state.Inventory[0].Key != first || checkpoint.state.Inventory[0].ETag != originalETag ||
		len(checkpoint.manifest) != 0 {
		t.Errorf("unexpected first checkpoint: %+v", checkpoint.state)
	}
	if err := checkpoint.db.Close(); err != nil {
		t.Fatal(err)
	}
	if signingPath != "" {
		for _, retry := range [][]string{unsignedArgs, append(slices.Clone(unsignedArgs), "--signing-key", wrongPath)} {
			if err := run(t.Context(), retry, &out); err == nil || !strings.Contains(err.Error(), "original signing key") {
				t.Fatalf("checkpoint accepted a missing or different signing key: %v", err)
			}
		}
	}
	if err := run(t.Context(), append(append([]string(nil), args...), "--vault-bucket", "different"), &out); err == nil ||
		!strings.Contains(err.Error(), "different source or vault") {
		t.Fatalf("checkpoint was accepted for a different vault: %v", err)
	}

	firstVaultKey := snapshotObjectKey(id, first)
	mu.Lock()
	sourceETag = `"changed"`
	mu.Unlock()
	if err := run(t.Context(), args, &out); err == nil || !strings.Contains(err.Error(), "source inventory changed") {
		t.Fatalf("expected a changed source inventory to block resume, got %v", err)
	}
	mu.Lock()
	sourceETag = originalETag
	found := vaultObjects[firstVaultKey]
	vaultObjects[firstVaultKey] = fixtureObject{body: []byte(wrongBody), headers: found.headers}
	mu.Unlock()
	if err := run(t.Context(), args, &out); err == nil || !strings.Contains(err.Error(), "destination checksum") {
		t.Fatalf("expected altered vault copy to block resume, got %v", err)
	}
	mu.Lock()
	vaultObjects[firstVaultKey] = found
	mu.Unlock()
	if err := run(t.Context(), args, &out); err == nil || !strings.Contains(err.Error(), "publish vault manifest") {
		t.Fatalf("expected failed manifest publication, got %v", err)
	}
	wantManifestPuts := 1
	if signingPath != "" {
		// The first publication failed before being stored. The second uses
		// the prepared bytes and succeeds on the vault but loses its response.
		if err := run(t.Context(), args, &out); err == nil || !strings.Contains(err.Error(), "publish vault manifest") {
			t.Fatalf("expected lost manifest acknowledgment, got %v", err)
		}
		wantManifestPuts = 2
	}
	if _, err := os.Stat(receiptPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unconfirmed publication left a receipt: %v", err)
	}

	checkpoint, err = openBackupCheckpoint(path, scope)
	if err != nil {
		t.Fatal(err)
	}
	planned := checkpoint.manifest
	if err := checkpoint.db.Close(); err != nil {
		t.Fatal(err)
	}
	if trustedKey != nil {
		var signed signedSnapshotManifest
		if err := json.Unmarshal(planned, &signed); err != nil || !ed25519.Verify(trustedKey, signed.Manifest, signed.Signature) {
			t.Fatalf("checkpoint lacks a valid signed manifest: %v", err)
		}
	}
	mu.Lock()
	previousLists := sourceLists
	sourceETag = `"after-publication"`
	mu.Unlock()
	if err := run(t.Context(), args, &out); err != nil {
		t.Fatalf("recover published backup: %v", err)
	}
	var report recoveryReport
	if err := json.Unmarshal(out.Bytes(), &report); err != nil || report.SnapshotID != id ||
		report.Objects != 2 || report.Bytes != 2*int64(len(body)) {
		t.Fatalf("invalid recovered backup report: %s, %v", out.Bytes(), err)
	}
	receipt, err := readSnapshotReceipt(receiptPath)
	if err != nil {
		t.Fatal(err)
	}
	prepared, err := decodeSnapshotManifest(planned, trustedKey)
	if err != nil || receipt.SnapshotID != id || !receipt.FinishedAt.Equal(prepared.FinishedAt) ||
		receipt.ManifestSHA256 != digest(planned) ||
		receipt.VaultScopeSHA256 != snapshotBucketScope(bucket{vaultEndpoint, "us-east-1", "vault"}) {
		t.Fatalf("receipt does not match the published manifest: %+v, %v", receipt, err)
	}
	info, err := os.Stat(receiptPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), args, io.Discard); err != nil {
		t.Fatalf("retry with an existing receipt: %v", err)
	}
	retried, err := os.Stat(receiptPath)
	if err != nil || !os.SameFile(info, retried) {
		t.Fatalf("retry replaced the original receipt: %v", err)
	}
	if err := run(t.Context(), slices.Delete(slices.Clone(args), 1, 3), io.Discard); err == nil ||
		!strings.Contains(err.Error(), "different snapshot or vault") {
		t.Fatalf("new backup accepted an occupied receipt path: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	marker := manifestKey(id)
	if len(puts) != 3 || len(vaultObjects) != 3 || puts[firstVaultKey] != 1 ||
		puts[snapshotObjectKey(id, last)] != 1 || puts[marker] != wantManifestPuts || reads[firstVaultKey] < 2 ||
		signingPath != "" && !bytes.Equal(rejectedManifest, planned) ||
		!bytes.Equal(vaultObjects[marker].body, planned) || sourceLists != previousLists {
		t.Fatalf("retry did not recover the original objects and manifest: puts=%v read=%v source lists=%d", puts, reads, sourceLists)
	}
}
