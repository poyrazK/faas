package sandboxes_test

// adr: 20261228053000 amendment 1 — a delete, a move and a new directory are
// checked and recorded for agentd, and two versions of a volume compared.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestEditVolumeFiles(t *testing.T) {
	f, s := volumeFilesFixture(t)
	remove := func(q string) *httptest.ResponseRecorder {
		return do(f.h.DeleteVolumeFile, http.MethodDelete, "/x?"+q, nil, nil)
	}
	move := func(body string) *httptest.ResponseRecorder {
		return do(f.h.MoveVolumeFile, http.MethodPost, "/x", strings.NewReader(body), nil)
	}
	mkdir := func(body string) *httptest.ResponseRecorder {
		return do(f.h.MakeVolumeDirectory, http.MethodPost, "/x", strings.NewReader(body), nil)
	}
	for name, tc := range map[string]struct {
		w    *httptest.ResponseRecorder
		want api.SandboxVolumeUpload
	}{
		"delete":           {remove("path=/a"), api.SandboxVolumeUpload{Operation: "delete", Path: "/a"}},
		"delete a tree":    {remove("path=d/e&recursive=true"), api.SandboxVolumeUpload{Operation: "delete", Path: "/d/e", Recursive: true}},
		"move":             {move(`{"from":"/a","to":"b/c"}`), api.SandboxVolumeUpload{Operation: "move", Path: "/a", ToPath: "/b/c"}},
		"make a directory": {mkdir(`{"path":"/a/b"}`), api.SandboxVolumeUpload{Operation: "mkdir", Path: "/a/b"}},
	} {
		tc.want.ID, tc.want.VolumeID, tc.want.State = filesUpload, filesVolume, api.SandboxVolumeUploadPending
		var got api.SandboxVolumeUpload
		if err := json.Unmarshal(tc.w.Body.Bytes(), &got); err != nil || tc.w.Code != http.StatusAccepted || got != tc.want {
			t.Errorf("%s = %d %s, want %+v", name, tc.w.Code, tc.w.Body, tc.want)
		}
	}
	if len(f.audits) != 4 || f.audits[0] != "sandbox.volume.file_changed" {
		t.Fatalf("audits = %v", f.audits)
	}
	clear(s.uploads)
	for name, w := range map[string]*httptest.ResponseRecorder{
		"no path": remove(""), "the root": remove("path=/"), "above it": remove("path=/../a"), "recursive maybe": remove("path=/a&recursive=maybe"),
		"a script": remove("path=/a%0arm"), "move nowhere": move(`{"from":"/a"}`), "move onto itself": move(`{"from":"/a","to":"a"}`),
		"move from nowhere": move(`{"to":"/a"}`), "mkdir nowhere": mkdir(`{}`),
	} {
		if problemCode(w) != api.CodeValidation || len(s.uploads) != 0 {
			t.Errorf("%s = %d %s", name, w.Code, w.Body)
		}
	}
	for code, err := range map[string]error{
		api.CodeSandboxVolumeInUse:         &agentstore.NamedVolumeInUseError{Volume: "data", Writer: "sbx-1"},
		api.CodeSandboxVolumeVersionBehind: agentstore.ErrNamedVolumeUnsaved,
		api.CodeSandboxVolumeNotFound:      agentstore.ErrNamedVolumeNotFound,
		api.ErrCapacity("").Code:           &agentstore.LimitError{Limit: "SandboxVolumeUploadsPendingMax", Max: 256, Observed: 257},
	} {
		s.begin = err
		if w := remove("path=/a"); problemCode(w) != code {
			t.Errorf("%v = %d %s", err, w.Code, w.Body)
		}
	}
}

func TestDiffVolume(t *testing.T) {
	f, s := volumeFilesFixture(t)
	storeVersion(t, f, filesOlder, map[string]string{"gone/x": "1", "dir/only-old": "22"})
	storeVersion(t, f, filesVersion, map[string]string{"new": "333", "dir/only-new": "4444"})
	diff := func(q string) (out api.SandboxVolumeDiff, w *httptest.ResponseRecorder) {
		w = do(f.h.DiffVolume, http.MethodGet, "/x?"+q, nil, nil)
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return out, w
	}
	changes := func(d api.SandboxVolumeDiff) (out []string) {
		for _, c := range d.Items {
			size := func(f *api.SandboxVolumeFile) int64 {
				if f == nil || f.Type == "dir" {
					return -1
				}
				return f.SizeBytes
			}
			out = append(out, fmt.Sprintf("%s %s %d %d", c.Change, c.Path, size(c.From), size(c.To)))
		}
		return out
	}
	d, w := diff("from=" + filesOlder)
	want := []string{"added /dir/only-new -1 4", "removed /dir/only-old 2 -1", "removed /gone -1 -1", "added /new -1 3"}
	if w.Code != http.StatusOK || d.From != filesOlder || d.To != filesVersion || d.Path != "/" || d.Truncated || !slices.Equal(changes(d), want) {
		t.Fatalf("diff = %d %s, want %v", w.Code, w.Body, want)
	}
	if d, w := diff("from=" + filesVersion + "&to=" + filesOlder + "&path=dir"); d.Path != "/dir" || !slices.Equal(changes(d), []string{"removed /dir/only-new 4 -1", "added /dir/only-old -1 2"}) {
		t.Fatalf("backwards = %d %s", w.Code, w.Body)
	}
	if d, w := diff("from=" + filesVersion); w.Code != http.StatusOK || len(d.Items) != 0 || !strings.Contains(w.Body.String(), `"items":[]`) {
		t.Fatalf("with itself = %d %s", w.Code, w.Body)
	}
	for q, code := range map[string]string{"": api.CodeValidation, "from=other": api.CodeSandboxVolumeVersionNotFound,
		"from=" + filesOlder + "&to=other": api.CodeSandboxVolumeVersionNotFound, "from=" + filesOlder + "&path=/none": api.CodeSandboxVolumeFileNotFound} {
		if _, w := diff(q); problemCode(w) != code {
			t.Errorf("%q = %d %s, want %s", q, w.Code, w.Body, code)
		}
	}
	s.vol.LatestVersion = nil
	if _, w := diff("from=" + filesOlder); problemCode(w) != api.CodeSandboxVolumeVersionNotFound {
		t.Errorf("no newest version = %d %s", w.Code, w.Body)
	}
	if n := f.h.VolumeReadsHeld(); n != 0 {
		t.Fatalf("%d reads still held", n)
	}
}

func TestDiffVolumeTruncates(t *testing.T) {
	f, _ := volumeFilesFixture(t)
	files := map[string]string{}
	for i := range api.SandboxVolumeDiffChangesMax + 1 {
		files[fmt.Sprintf("d/%05d", i)] = ""
	}
	files["e"] = ""
	storeVersion(t, f, filesOlder, map[string]string{"d/a": ""})
	storeVersion(t, f, filesVersion, files)
	w := do(f.h.DiffVolume, http.MethodGet, "/x?from="+filesOlder, nil, nil)
	var out api.SandboxVolumeDiff
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || !out.Truncated || len(out.Items) != api.SandboxVolumeDiffChangesMax {
		t.Fatalf("diff = %d, %d changes, truncated %v", w.Code, len(out.Items), out.Truncated)
	}
}
