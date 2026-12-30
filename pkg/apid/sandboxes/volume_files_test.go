package sandboxes_test

// adr: 20261228053000 — with FAAS_SANDBOX_VOLUME_FILES a volume is rolled
// back, its stored versions' files are listed and downloaded without a
// session, and an upload is stored before agentd hears of it. An upload that
// fails leaves neither row nor bytes.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/volbackup"
)

const (
	filesVolume  = "33333333-3333-4333-8333-333333333333"
	filesVersion = "44444444-4444-4444-8444-444444444444"
	filesOlder   = "55555555-5555-4555-8555-555555555555"
	filesUpload  = "66666666-6666-4666-8666-666666666666"
)

// volumeFileStore serves one volume.
type volumeFileStore struct {
	*fakeStore
	vol     agentstore.SandboxNamedVolume
	mu      sync.Mutex // guards uploads: requests run at once
	uploads map[string]agentstore.SandboxVolumeUpload
	// begin and receive fail their call.
	begin, receive error
	rollback       error
	// late: receive fails after the upload was received.
	late bool
}

func (s *volumeFileStore) CreateSandboxNamedVolume(context.Context, agentstore.SandboxNamedVolumeCreate) (agentstore.SandboxNamedVolume, error) {
	return s.vol, nil
}

func (s *volumeFileStore) SandboxNamedVolume(_ context.Context, acct, ref string) (agentstore.SandboxNamedVolume, error) {
	if acct != account || ref != s.vol.Name && ref != s.vol.ID {
		return agentstore.SandboxNamedVolume{}, agentstore.ErrNamedVolumeNotFound
	}
	return s.vol, nil
}

func (s *volumeFileStore) SandboxNamedVolumes(context.Context, string, int) ([]agentstore.SandboxNamedVolume, error) {
	return []agentstore.SandboxNamedVolume{s.vol}, nil
}

func (s *volumeFileStore) SandboxNamedVolumeVersions(context.Context, string, string, int) ([]agentstore.SandboxNamedVolumeVersion, error) {
	return nil, nil
}

func (s *volumeFileStore) GrowSandboxNamedVolume(context.Context, string, string, int) (agentstore.SandboxNamedVolume, error) {
	return s.vol, nil
}

func (s *volumeFileStore) DeleteSandboxNamedVolume(context.Context, string, string) (string, error) {
	return s.vol.ID, nil
}

func (s *volumeFileStore) RequestSandboxNamedVolumeVersion(context.Context, string, string) (agentstore.SandboxNamedVolume, bool, error) {
	return s.vol, false, nil
}

func (s *volumeFileStore) RollbackSandboxNamedVolume(_ context.Context, _, _, version string) (agentstore.SandboxNamedVolume, error) {
	v := s.vol
	if version != v.LatestVersion.ID {
		v.CopyFromVersionID = version
	}
	return v, s.rollback
}

func (s *volumeFileStore) StoredSandboxNamedVolumeVersion(_ context.Context, volume, version string) (bool, error) {
	return volume == filesVolume && (version == filesVersion || version == filesOlder), nil
}

func (s *volumeFileStore) BeginSandboxVolumeUpload(_ context.Context, _, _, path string, mode uint32) (agentstore.SandboxVolumeUpload, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.begin != nil {
		return agentstore.SandboxVolumeUpload{}, s.begin
	}
	u := agentstore.SandboxVolumeUpload{ID: filesUpload, VolumeID: filesVolume, Operation: "upload", Path: path, Mode: mode, State: "receiving"}
	s.uploads[u.ID] = u
	return u, nil
}

func (s *volumeFileStore) ReceiveSandboxVolumeUpload(_ context.Context, _, _, id string, size int64, sum string) (agentstore.SandboxVolumeUpload, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.receive != nil && !s.late {
		return agentstore.SandboxVolumeUpload{}, s.receive
	}
	u := s.uploads[id]
	u.State, u.SizeBytes, u.SHA256 = "pending", size, sum
	s.uploads[id] = u
	return u, s.receive
}

func (s *volumeFileStore) AbandonSandboxVolumeUpload(_ context.Context, id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.uploads[id].State != "pending", nil
}

func (s *volumeFileStore) DropSandboxVolumeUpload(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.uploads, id)
	return nil
}

func (s *volumeFileStore) SandboxVolumeUpload(_ context.Context, _, _, id string) (agentstore.SandboxVolumeUpload, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.uploads[id]
	if !ok {
		return u, agentstore.ErrVolumeUploadNotFound
	}
	return u, nil
}

func (s *volumeFileStore) EditSandboxVolumeFiles(_ context.Context, _, _ string, e agentstore.SandboxVolumeEdit) (agentstore.SandboxVolumeUpload, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.begin != nil {
		return agentstore.SandboxVolumeUpload{}, s.begin
	}
	u := agentstore.SandboxVolumeUpload{ID: filesUpload, VolumeID: filesVolume, Operation: e.Operation, Path: e.Path, ToPath: e.ToPath,
		Recursive: e.Recursive, Mode: e.Mode, State: "pending", SHA256: "of no bytes"}
	s.uploads[u.ID] = u
	return u, nil
}

func volumeFilesFixture(t *testing.T) (*fixture, *volumeFileStore) {
	t.Helper()
	f := newFixture(t)
	blobs, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := &volumeFileStore{fakeStore: f.store, uploads: map[string]agentstore.SandboxVolumeUpload{}, vol: agentstore.SandboxNamedVolume{ID: filesVolume,
		AccountID: account, Name: "data", SizeGB: 1, LatestVersion: &agentstore.SandboxNamedVolumeVersion{ID: filesVersion}}}
	f.h.Store, f.h.Files = s, blobs
	f.h.Persistent, f.h.NamedVolumes, f.h.VolumeFiles = true, true, true
	return f, s
}

// storeVersion backs up an ext4 image of files as the volume's version.
func storeVersion(t *testing.T, f *fixture, version string, files map[string]string) {
	t.Helper()
	mke2fs := ""
	for _, p := range []string{"mke2fs", "/usr/sbin/mke2fs", "/sbin/mke2fs", "/opt/homebrew/opt/e2fsprogs/sbin/mke2fs"} {
		if found, err := exec.LookPath(p); err == nil {
			mke2fs = found
			break
		}
	}
	if mke2fs == "" {
		t.Skip("mke2fs is not installed")
	}
	dir := t.TempDir()
	tree := filepath.Join(dir, "tree")
	for p, data := range files {
		p = filepath.Join(tree, p)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(data), 0o640); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("a.txt", filepath.Join(tree, "link")); err != nil {
		t.Fatal(err)
	}
	img := filepath.Join(dir, "img")
	if out, err := exec.Command(mke2fs, "-q", "-F", "-t", "ext4", "-b", "4096", "-d", tree, img, "32M").CombinedOutput(); err != nil {
		t.Fatalf("mke2fs: %v: %s", err, out)
	}
	if _, _, err := volbackup.Backup(context.Background(), f.h.Files, account, filesVolume, version, img, nil, nil, time.Now()); err != nil {
		t.Fatal(err)
	}
}

// do runs a handler with the request's headers and answers the recording.
func do(h func(http.ResponseWriter, *http.Request, state.Account), method, target string, body io.Reader, header http.Header, values ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, body)
	r.SetPathValue("id", "data")
	for i := 0; i+1 < len(values); i += 2 {
		r.SetPathValue(values[i], values[i+1])
	}
	for k, v := range header {
		r.Header[k] = v
	}
	w := httptest.NewRecorder()
	h(w, r, pro())
	return w
}

func problemCode(w *httptest.ResponseRecorder) string {
	var p api.Problem
	_ = json.Unmarshal(w.Body.Bytes(), &p)
	return p.Code
}

func TestVolumeFilesFollowTheSwitch(t *testing.T) {
	f, _ := volumeFilesFixture(t)
	f.h.VolumeFiles = false
	for name, h := range map[string]func(http.ResponseWriter, *http.Request, state.Account){"rollback": f.h.RollbackVolume, "list": f.h.ListVolumeFiles,
		"download": f.h.DownloadVolumeFile, "upload": f.h.UploadVolumeFile, "upload status": f.h.GetVolumeUpload,
		"delete": f.h.DeleteVolumeFile, "move": f.h.MoveVolumeFile, "mkdir": f.h.MakeVolumeDirectory, "diff": f.h.DiffVolume} {
		if w := do(h, http.MethodGet, "/x?path=/a&from=v", strings.NewReader("{}"), nil); problemCode(w) != api.CodeSandboxUnsupported {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
}

func TestRollbackVolume(t *testing.T) {
	f, s := volumeFilesFixture(t)
	call := func(body string) *httptest.ResponseRecorder {
		return do(f.h.RollbackVolume, http.MethodPost, "/x", strings.NewReader(body), nil)
	}
	w := call(`{"version":"` + filesOlder + `"}`)
	var v api.SandboxVolume
	_ = json.Unmarshal(w.Body.Bytes(), &v)
	if w.Code != http.StatusAccepted || v.CopyFromVersion != filesOlder || len(f.audits) != 1 || f.audits[0] != "sandbox.volume.rolled_back" {
		t.Fatalf("rollback = %d %s, audits %v", w.Code, w.Body, f.audits)
	}
	if w := call(`{"version":"` + filesVersion + `"}`); w.Code != http.StatusOK || len(f.audits) != 1 {
		t.Fatalf("to the newest = %d, audits %v", w.Code, f.audits)
	}
	if w := call(`{}`); problemCode(w) != api.CodeValidation {
		t.Fatalf("without a version = %d %s", w.Code, w.Body)
	}
	for code, err := range map[string]error{
		api.CodeSandboxVolumeInUse:           &agentstore.NamedVolumeInUseError{Volume: "data", Writer: "sbx-1"},
		api.CodeSandboxVolumeCopying:         agentstore.ErrNamedVolumeCopying,
		api.CodeSandboxVolumeUploading:       agentstore.ErrNamedVolumeUploading,
		api.CodeSandboxVolumeVersionBehind:   agentstore.ErrNamedVolumeUnsaved,
		api.CodeSandboxVolumeVersionNotFound: agentstore.ErrNamedVolumeVersionNotFound,
		api.CodeSandboxVolumeNotFound:        agentstore.ErrNamedVolumeNotFound,
	} {
		s.rollback = err
		if w := call(`{"version":"v"}`); w.Code < 400 || w.Code >= 500 || problemCode(w) != code {
			t.Errorf("%v = %d %s", err, w.Code, w.Body)
		}
	}
}

func TestListVolumeFiles(t *testing.T) {
	f, s := volumeFilesFixture(t)
	storeVersion(t, f, filesVersion, map[string]string{"a.txt": "hello", "dir/x": "1", "dir/y": "22", "dir/z": "333"})
	storeVersion(t, f, filesOlder, map[string]string{"old": ""})
	list := func(q string) (api.SandboxVolumeFileList, *httptest.ResponseRecorder) {
		w := do(f.h.ListVolumeFiles, http.MethodGet, "/x?"+q, nil, nil)
		var out api.SandboxVolumeFileList
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return out, w
	}
	out, w := list("")
	if w.Code != http.StatusOK || out.Version != filesVersion || out.Path != "/" || len(out.Items) != 4 || out.NextCursor != "" {
		t.Fatalf("root = %d %s", w.Code, w.Body)
	}
	if a, d, l := out.Items[0], out.Items[1], out.Items[2]; a.Name != "a.txt" || a.Type != "file" || a.SizeBytes != 5 || a.Mode != "0640" || a.ModifiedAt.IsZero() ||
		d.Name != "dir" || d.Type != "dir" || l.Name != "link" || l.Type != "symlink" || l.Target != "a.txt" {
		t.Fatalf("root = %+v", out.Items)
	}
	// Page by page.
	var names []string
	for cursor := ""; ; {
		out, w := list("path=dir&limit=2&cursor=" + url.QueryEscape(cursor))
		if w.Code != http.StatusOK || len(names) > 3 {
			t.Fatalf("page after %q = %d %s", cursor, w.Code, w.Body)
		}
		for _, i := range out.Items {
			names = append(names, i.Name)
		}
		if cursor = out.NextCursor; cursor == "" {
			break
		}
	}
	if strings.Join(names, " ") != "x y z" {
		t.Fatalf("pages = %v", names)
	}
	if out, w := list("version=" + filesOlder); out.Version != filesOlder || out.Items[len(out.Items)-1].Name != "old" {
		t.Fatalf("the older version = %d %s", w.Code, w.Body)
	}
	for q, code := range map[string]string{"path=/none": api.CodeSandboxVolumeFileNotFound, "path=/a.txt": api.CodeSandboxVolumeFileUnreadable,
		"version=v9": api.CodeSandboxVolumeVersionNotFound, "limit=0": api.CodeValidation, "limit=9999": api.CodeValidation} {
		if _, w := list(q); problemCode(w) != code {
			t.Errorf("%s = %d %s", q, w.Code, w.Body)
		}
	}
	// Escaping the root is the root.
	if out, _ := list("path=../../.."); out.Path != "/" || len(out.Items) != 4 {
		t.Fatalf("above the root = %+v", out)
	}
	s.vol.LatestVersion = nil
	if out, w := list(""); w.Code != http.StatusOK || out.Version != "" || out.Items == nil || len(out.Items) != 0 {
		t.Fatalf("an empty volume = %d %s", w.Code, w.Body)
	}
	if _, w := list("path=/dir"); w.Code != http.StatusNotFound {
		t.Fatalf("a directory of an empty volume = %d", w.Code)
	}
}

func TestDownloadVolumeFile(t *testing.T) {
	f, _ := volumeFilesFixture(t)
	storeVersion(t, f, filesVersion, map[string]string{"a.txt": "hello world", "empty": "", "dir/x": "1"})
	get := func(path string, header http.Header) *httptest.ResponseRecorder {
		return do(f.h.DownloadVolumeFile, http.MethodGet, "/x?path="+url.QueryEscape(path), nil, header)
	}
	w := get("/a.txt", nil)
	h := w.Header()
	if w.Code != http.StatusOK || w.Body.String() != "hello world" || h.Get(api.SandboxVolumeVersionHeader) != filesVersion || h.Get("ETag") == "" ||
		h.Get("Content-Type") != "application/octet-stream" || h.Get("Content-Disposition") != "attachment" || h.Get("X-Content-Type-Options") != "nosniff" ||
		h.Get("Content-Length") != "11" || !strings.Contains(h.Get("Cache-Control"), "no-store") {
		t.Fatalf("download = %d %v %q", w.Code, h, w.Body)
	}
	if w := get("/a.txt", http.Header{"Range": {"bytes=6-8"}}); w.Code != http.StatusPartialContent || w.Body.String() != "wor" || w.Header().Get("Content-Range") != "bytes 6-8/11" {
		t.Fatalf("range = %d %q", w.Code, w.Body)
	}
	if w := get("/a.txt", http.Header{"If-None-Match": {h.Get("ETag")}}); w.Code != http.StatusNotModified {
		t.Fatalf("unchanged = %d", w.Code)
	}
	if w := get("/empty", nil); w.Code != http.StatusOK || w.Body.Len() != 0 {
		t.Fatalf("empty = %d %q", w.Code, w.Body)
	}
	for p, code := range map[string]string{"/none": api.CodeSandboxVolumeFileNotFound, "/a.txt/b": api.CodeSandboxVolumeFileNotFound,
		"/dir": api.CodeSandboxVolumeFileUnreadable, "/link": api.CodeSandboxVolumeFileUnreadable, "": api.CodeSandboxVolumeFileUnreadable} {
		if w := get(p, nil); problemCode(w) != code || w.Header().Get("ETag") != "" {
			t.Errorf("%q = %d %s", p, w.Code, w.Body)
		}
	}
	// The version's data is gone from under the row.
	if err := f.h.Files.Delete(context.Background(), volbackup.ManifestKey(account, filesVolume, filesVersion)); err != nil {
		t.Fatal(err)
	}
	if w := get("/a.txt", nil); problemCode(w) != api.CodeSandboxVolumeVersionNotFound {
		t.Fatalf("a deleted version = %d %s", w.Code, w.Body)
	}
}

func TestUploadVolumeFile(t *testing.T) {
	f, s := volumeFilesFixture(t)
	ctx := context.Background()
	key := volbackup.UploadKey(account, filesUpload)
	put := func(q string, body io.Reader) *httptest.ResponseRecorder {
		return do(f.h.UploadVolumeFile, http.MethodPut, "/x?"+q, body, nil)
	}
	kept := func() (string, bool) {
		rc, err := f.h.Files.Get(ctx, key)
		if err != nil {
			return "", false
		}
		defer func() { _ = rc.Close() }()
		b, _ := io.ReadAll(rc)
		return string(b), true
	}
	w := put("path=/m/a.bin&mode=755", strings.NewReader("data"))
	sum := sha256.Sum256([]byte("data"))
	var u api.SandboxVolumeUpload
	_ = json.Unmarshal(w.Body.Bytes(), &u)
	if w.Code != http.StatusAccepted || u.State != api.SandboxVolumeUploadPending || u.Path != "/m/a.bin" || u.SizeBytes != 4 ||
		u.SHA256 != hex.EncodeToString(sum[:]) || s.uploads[filesUpload].Mode != 0o755 || len(f.audits) != 1 {
		t.Fatalf("upload = %d %s, %+v", w.Code, w.Body, s.uploads)
	}
	if got, ok := kept(); !ok || got != "data" {
		t.Fatalf("kept %q, %v", got, ok)
	}
	if w := do(f.h.GetVolumeUpload, http.MethodGet, "/x", nil, nil, "upload_id", filesUpload); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"pending"`) {
		t.Fatalf("status = %d %s", w.Code, w.Body)
	}
	if w := do(f.h.GetVolumeUpload, http.MethodGet, "/x", nil, nil, "upload_id", "other"); problemCode(w) != api.CodeSandboxVolumeFileNotFound {
		t.Fatalf("an unknown upload = %d %s", w.Code, w.Body)
	}

	reset := func() {
		delete(s.uploads, filesUpload)
		_ = f.h.Files.Delete(ctx, key)
	}
	for name, tc := range map[string]struct {
		query string
		body  io.Reader
		begin error
		recv  error
		code  string
	}{
		"no path":       {body: strings.NewReader("x"), code: api.CodeValidation},
		"a bad path":    {query: "path=/a%20b", body: strings.NewReader("x"), code: api.CodeValidation},
		"above root":    {query: "path=/../a", body: strings.NewReader("x"), code: api.CodeValidation},
		"a bad mode":    {query: "path=/a&mode=4755", body: strings.NewReader("x"), code: api.CodeValidation},
		"too large":     {query: "path=/a", body: bytes.NewReader(make([]byte, api.SandboxVolumeUploadMaxBytes+1)), code: api.CodeSandboxVolumeFileTooLarge},
		"no length":     {query: "path=/a", body: io.LimitReader(zeros{}, int64(api.SandboxVolumeUploadMaxBytes)+1), code: api.CodeSandboxVolumeFileTooLarge},
		"a cut body":    {query: "path=/a", body: io.MultiReader(strings.NewReader("x"), failing{io.ErrUnexpectedEOF}), code: api.CodeValidation},
		"a writer":      {query: "path=/a", body: strings.NewReader("x"), begin: &agentstore.NamedVolumeInUseError{Volume: "data", Writer: "s"}, code: api.CodeSandboxVolumeInUse},
		"a late writer": {query: "path=/a", body: strings.NewReader("x"), recv: &agentstore.NamedVolumeInUseError{Volume: "data", Writer: "s"}, code: api.CodeSandboxVolumeInUse},
		"a full queue":  {query: "path=/a", body: strings.NewReader("x"), begin: &agentstore.LimitError{Limit: "SandboxVolumeUploadsPendingMax", Max: 256, Observed: 257}, code: api.ErrCapacity("").Code},
	} {
		t.Run(name, func(t *testing.T) {
			reset()
			s.begin, s.receive = tc.begin, tc.recv
			if w := put(tc.query, tc.body); w.Code < 400 || problemCode(w) != tc.code {
				t.Fatalf("= %d %s, want %s", w.Code, w.Body, tc.code)
			}
			if _, ok := kept(); ok || len(s.uploads) != 0 {
				t.Fatalf("left behind: bytes %v, rows %v", ok, s.uploads)
			}
		})
	}
}

// The answer to the upload that agentd has now was lost: its bytes stay.
func TestUploadVolumeFileReceivedAfterAll(t *testing.T) {
	f, s := volumeFilesFixture(t)
	s.receive, s.late = errors.New("connection reset"), true
	if w := do(f.h.UploadVolumeFile, http.MethodPut, "/x?path=/a", strings.NewReader("data"), nil); w.Code < 500 {
		t.Fatalf("upload = %d %s", w.Code, w.Body)
	}
	rc, err := f.h.Files.Get(context.Background(), volbackup.UploadKey(account, filesUpload))
	if err != nil || s.uploads[filesUpload].State != "pending" {
		t.Fatalf("a pending upload lost its bytes: %v, %+v", err, s.uploads)
	}
	_ = rc.Close()
}

// Names that are no UTF-8 page as well as others do.
func TestListVolumeFilesOfAnyName(t *testing.T) {
	f, _ := volumeFilesFixture(t)
	files := map[string]string{}
	for i := range 5 {
		files["d/\xf1"+string(rune('a'+i))] = strings.Repeat("x", i+1)
	}
	if err := os.WriteFile(filepath.Join(t.TempDir(), "\xf1"), nil, 0o600); err != nil {
		t.Skipf("this filesystem takes only UTF-8 names: %v", err)
	}
	storeVersion(t, f, filesVersion, files)
	var sizes []int64
	for cursor, page := "", 0; ; page++ {
		w := do(f.h.ListVolumeFiles, http.MethodGet, "/x?path=/d&limit=2&cursor="+url.QueryEscape(cursor), nil, nil)
		var out api.SandboxVolumeFileList
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		if w.Code != http.StatusOK || page > 3 {
			t.Fatalf("page %d = %d %s", page, w.Code, w.Body)
		}
		for _, i := range out.Items {
			sizes = append(sizes, i.SizeBytes)
		}
		if cursor = out.NextCursor; cursor == "" {
			break
		}
	}
	if !slices.Equal(sizes, []int64{1, 2, 3, 4, 5}) {
		t.Fatalf("listed files of %v bytes", sizes)
	}
	if w := do(f.h.ListVolumeFiles, http.MethodGet, "/x?cursor=%21", nil, nil); problemCode(w) != api.CodeValidation {
		t.Fatalf("a made-up cursor = %d %s", w.Code, w.Body)
	}
}

// stalled is a client that takes nothing until let go.
type stalled struct {
	*httptest.ResponseRecorder
	started, resume chan struct{}
	once            sync.Once
}

func (s *stalled) Write(p []byte) (int, error) {
	s.once.Do(func() { close(s.started) })
	<-s.resume
	return s.ResponseRecorder.Write(p)
}

// Slow downloads count against their account and hold up no other's.
func TestSlowVolumeDownloads(t *testing.T) {
	f, _ := volumeFilesFixture(t)
	storeVersion(t, f, filesVersion, map[string]string{"a.txt": "hello"})
	resume := make(chan struct{})
	var wg sync.WaitGroup
	var clients []*stalled
	for range api.SandboxVolumeOpensPerAccount {
		w := &stalled{ResponseRecorder: httptest.NewRecorder(), started: make(chan struct{}), resume: resume}
		clients = append(clients, w)
		wg.Go(func() {
			r := httptest.NewRequest(http.MethodGet, "/x?path=/a.txt", nil)
			r.SetPathValue("id", "data")
			f.h.DownloadVolumeFile(w, r, pro())
		})
		<-w.started
	}
	list := func(acct state.Account) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "/x", nil)
		r.SetPathValue("id", "data")
		w := httptest.NewRecorder()
		f.h.ListVolumeFiles(w, r, acct)
		return w
	}
	if w := list(pro()); problemCode(w) != api.ErrCapacity("").Code {
		t.Errorf("one more of the account's = %d %s", w.Code, w.Body)
	}
	// Another account gets as far as its own volumes.
	other := pro()
	other.ID = "77777777-7777-4777-8777-777777777777"
	if w := list(other); problemCode(w) != api.CodeSandboxVolumeNotFound {
		t.Errorf("another account's = %d %s", w.Code, w.Body)
	}
	close(resume)
	wg.Wait()
	for _, c := range clients {
		if c.Body.String() != "hello" {
			t.Errorf("a slow client got %q", c.Body)
		}
	}
	if w := list(pro()); w.Code != http.StatusOK {
		t.Errorf("afterwards = %d %s", w.Code, w.Body)
	}
}

// Several ranges would be read by a goroutine that outlives the request.
func TestDownloadVolumeFileSeveralRanges(t *testing.T) {
	f, _ := volumeFilesFixture(t)
	storeVersion(t, f, filesVersion, map[string]string{"a.txt": "hello"})
	for ranges, want := range map[string]struct {
		code int
		body string
	}{"bytes=0-0,2-3": {http.StatusOK, "hello"}, "bytes=2-3": {http.StatusPartialContent, "ll"}} {
		w := do(f.h.DownloadVolumeFile, http.MethodGet, "/x?path=/a.txt", nil, http.Header{"Range": {ranges}})
		if w.Code != want.code || w.Body.String() != want.body {
			t.Errorf("%s = %d %q", ranges, w.Code, w.Body)
		}
	}
}

// Uploads being received are staged on apid's disk: an account has a few.
func TestVolumeUploadsAtOnce(t *testing.T) {
	f, _ := volumeFilesFixture(t)
	var wg sync.WaitGroup
	var bodies []*io.PipeWriter
	for range api.SandboxVolumeReceivesPerAccount {
		r, w := io.Pipe()
		bodies = append(bodies, w)
		wg.Go(func() {
			if got := do(f.h.UploadVolumeFile, http.MethodPut, "/x?path=/a", r, nil); got.Code != http.StatusAccepted {
				t.Errorf("upload = %d %s", got.Code, got.Body)
			}
		})
		// Taken once apid reads the body.
		if _, err := w.Write([]byte("a")); err != nil {
			t.Fatal(err)
		}
	}
	if w := do(f.h.UploadVolumeFile, http.MethodPut, "/x?path=/a", strings.NewReader("a"), nil); problemCode(w) != api.ErrCapacity("").Code {
		t.Errorf("one more = %d %s", w.Code, w.Body)
	}
	for _, w := range bodies {
		_ = w.Close()
	}
	wg.Wait()
	if w := do(f.h.UploadVolumeFile, http.MethodPut, "/x?path=/a", strings.NewReader("a"), nil); w.Code != http.StatusAccepted {
		t.Errorf("afterwards = %d %s", w.Code, w.Body)
	}
}

// slowChunks is a store whose chunks never come; opened tells of each asked.
type slowChunks struct {
	storage.StorageBackend
	opened chan struct{}
}

func (s slowChunks) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	if strings.Contains(key, filesVersion) {
		return s.StorageBackend.Get(ctx, key)
	}
	select {
	case s.opened <- struct{}{}:
	default:
	}
	<-ctx.Done()
	return nil, ctx.Err()
}

// Opening a version a customer made slow ends in 30 s, for a download too,
// and an account has only some of the reads meanwhile.
func TestOpeningAVolumeIsBounded(t *testing.T) {
	f, _ := volumeFilesFixture(t)
	storeVersion(t, f, filesVersion, map[string]string{"a.txt": "hello"})
	slow := slowChunks{StorageBackend: f.h.Files, opened: make(chan struct{}, 1)}
	synctest.Test(t, func(t *testing.T) {
		f.h.Files = slow
		started := time.Now()
		var wg sync.WaitGroup
		for range api.SandboxVolumeOpensPerAccount {
			wg.Go(func() {
				if w := do(f.h.DownloadVolumeFile, http.MethodGet, "/x?path=/a.txt", nil, nil); problemCode(w) != api.ErrCapacity("").Code {
					t.Errorf("download = %d %s", w.Code, w.Body)
				}
			})
		}
		synctest.Wait()
		if n := f.h.VolumeReadsHeld(); n != api.SandboxVolumeReadsPerAccount {
			t.Errorf("the account holds %d reads", n)
		}
		wg.Wait()
		if took := time.Since(started); took > time.Minute || f.h.VolumeReadsHeld() != 0 {
			t.Errorf("held for %s, %d still", took, f.h.VolumeReadsHeld())
		}
	})
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { clear(p); return len(p), nil }

type failing struct{ err error }

func (f failing) Read([]byte) (int, error) { return 0, errors.Join(f.err) }
