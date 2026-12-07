package sandboxes_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
)

func TestSandboxArchiveLinkPrivacyAndExpiry(t *testing.T) {
	f := newFixture(t)
	files, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	backend := &archiveReadProbe{StorageBackend: files}
	f.h.Files = backend
	const (
		id      = "193cacae-17d5-41b7-a351-47e4a9d077cc"
		otherID = "8e2d08e7-6630-4154-b96e-dac3aa030f88"
		archive = "immutable archive fixture"
	)
	digest := sha256.Sum256([]byte(archive))
	key := agentstore.SandboxSnapshotKey(account, id)
	if err := files.Put(t.Context(), key, strings.NewReader(archive)); err != nil {
		t.Fatal(err)
	}
	expires := f.now.Add(2 * time.Minute)
	f.store.snapshots = []agentstore.SandboxSnapshot{{
		ID: id, AccountID: account, State: agentstore.SandboxSnapshotReady, StorageKey: key,
		Bytes: int64(len(archive)), SHA256: fmt.Sprintf("%x", digest), ExpiresAt: expires,
	}}

	var link api.SandboxArchiveLink
	path := "/v1/sandbox-snapshots/" + id + "/archive-link"
	if code := f.call(t, f.h.CreateArchiveLink, pro(), http.MethodPost, path, "", id, &link); code != http.StatusCreated {
		t.Fatalf("mint archive link = %d", code)
	}
	if link.SnapshotID != id || link.Bytes != int64(len(archive)) || link.SHA256 != fmt.Sprintf("%x", digest) || !link.ExpiresAt.Equal(expires) {
		t.Fatalf("link receipt %+v", link)
	}
	otherAccount := pro()
	otherAccount.ID = "d24d493d-7f10-4e25-9d44-6d530a816f7c"
	if code := f.call(t, f.h.CreateArchiveLink, otherAccount, http.MethodPost, path, "", id, nil); code != http.StatusNotFound {
		t.Fatalf("cross-account mint = %d", code)
	}

	download := func(target, id string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, target, nil)
		r.SetPathValue("id", id)
		w := httptest.NewRecorder()
		f.h.DownloadArchive(w, r)
		return w
	}
	w := download(link.URL, id)
	if w.Code != http.StatusOK || w.Body.String() != archive ||
		w.Header().Get("Content-Digest") != "sha-256=:"+base64.StdEncoding.EncodeToString(digest[:])+":" ||
		w.Header().Get("Cache-Control") != "private, no-store" || w.Header().Get("Accept-Ranges") != "bytes" {
		t.Fatalf("download = %d %s %v", w.Code, w.Body.String(), w.Header())
	}
	if backend.ranges != 1 || backend.gets != 0 {
		t.Fatalf("full download opened %d streaming readers and %d ordinary readers", backend.ranges, backend.gets)
	}
	head := httptest.NewRequest(http.MethodHead, link.URL, nil)
	head.SetPathValue("id", id)
	headers := httptest.NewRecorder()
	f.h.DownloadArchive(headers, head)
	if headers.Code != http.StatusOK || headers.Body.Len() != 0 ||
		headers.Header().Get("Content-Length") != fmt.Sprint(len(archive)) || backend.ranges != 1 || backend.gets != 0 {
		t.Fatalf("HEAD = %d %v, %d bytes, %d range reads, %d ordinary reads",
			headers.Code, headers.Header(), headers.Body.Len(), backend.ranges, backend.gets)
	}
	for _, tc := range []struct {
		name, header, wantRange, wantBody string
		status                            int
	}{
		{"suffix", "bytes=-7", fmt.Sprintf("bytes %d-%d/%d", len(archive)-7, len(archive)-1, len(archive)), "fixture", http.StatusPartialContent},
		{"resume", "bytes=10-", fmt.Sprintf("bytes 10-%d/%d", len(archive)-1, len(archive)), archive[10:], http.StatusPartialContent},
		{"one byte", "bytes=0-0", fmt.Sprintf("bytes 0-0/%d", len(archive)), archive[:1], http.StatusPartialContent},
		{"unsatisfiable", "bytes=200-", fmt.Sprintf("bytes */%d", len(archive)), "", http.StatusRequestedRangeNotSatisfiable},
		{"multiple", "bytes=0-1,3-5", fmt.Sprintf("bytes */%d", len(archive)), "", http.StatusRequestedRangeNotSatisfiable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, link.URL, nil)
			r.SetPathValue("id", id)
			r.Header.Set("Range", tc.header)
			w := httptest.NewRecorder()
			f.h.DownloadArchive(w, r)
			if w.Code != tc.status || w.Header().Get("Content-Range") != tc.wantRange || w.Body.String() != tc.wantBody ||
				w.Header().Get("Content-Digest") != "" {
				t.Fatalf("range = %d %q %v", w.Code, w.Body.String(), w.Header())
			}
		})
	}
	if w := download(strings.Replace(link.URL, id, otherID, 1), otherID); w.Code != http.StatusNotFound {
		t.Fatalf("wrong snapshot download = %d", w.Code)
	}
	if w := download(strings.SplitN(link.URL, "?", 2)[0], id); w.Code != http.StatusNotFound {
		t.Fatalf("unsigned download = %d", w.Code)
	}
	f.store.snapshots[0].RequiresAppRead = true
	if code := f.call(t, f.h.CreateArchiveLink, pro(), http.MethodPost, path, "", id, nil); code != http.StatusForbidden {
		t.Fatalf("protected archive link = %d", code)
	}
	if w := download(link.URL, id); w.Code != http.StatusNotFound {
		t.Fatalf("protected archive download = %d", w.Code)
	}
	f.store.snapshots[0].RequiresAppRead = false
	f.now = expires
	if w := download(link.URL, id); w.Code != http.StatusNotFound {
		t.Fatalf("expired download = %d", w.Code)
	}
}

type archiveReadProbe struct {
	storage.StorageBackend
	ranges, gets int
}

func (p *archiveReadProbe) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	p.gets++
	return p.StorageBackend.Get(ctx, key)
}

func (p *archiveReadProbe) GetRange(ctx context.Context, key string, offset, length int64) (io.ReadCloser, error) {
	p.ranges++
	return storage.GetRange(ctx, p.StorageBackend, key, offset, length)
}
