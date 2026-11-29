// adr: 20261129120000 §2
package agentd_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentd"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
)

// refSource serves an archive for any ref and resolves it to commit.
type refSource struct {
	archive []byte
	refs    []string
}

func (f *refSource) StreamSourceRef(_ context.Context, _ string, _ int64, _, ref string, _ int64) (*githubdgrpc.StreamSourceRefResult, error) {
	f.refs = append(f.refs, ref)
	return &githubdgrpc.StreamSourceRefResult{Body: io.NopCloser(bytes.NewReader(f.archive)),
		Stats: &githubdgrpc.StreamSourceRefStats{ResolvedCommitSHA: commit}}, nil
}

// memSources keeps sources and session commits in memory.
type memSources struct {
	kept    map[string]agentstore.StoredSandboxSource
	used    map[string]time.Time
	commits map[string]string
}

func (m *memSources) UseSandboxSource(_ context.Context, accountID string, _ int64, repository, commit string) (agentstore.StoredSandboxSource, bool, error) {
	s, ok := m.kept[accountID+repository+commit]
	return s, ok, nil
}

func (m *memSources) RecordSandboxSource(_ context.Context, accountID string, _ int64, repository, commit string, src agentstore.StoredSandboxSource) error {
	src.ID = accountID + repository + commit
	m.kept[src.ID] = src
	return nil
}

func (m *memSources) RecordSandboxSourceCommit(_ context.Context, id, _, commit string) error {
	m.commits[id] = commit
	return nil
}

func (m *memSources) StaleSandboxSources(_ context.Context, cutoff time.Time, _ int) ([]agentstore.StoredSandboxSource, error) {
	var out []agentstore.StoredSandboxSource
	for id, s := range m.kept {
		if m.used[id].Before(cutoff) {
			out = append(out, s)
		}
	}
	return out, nil
}

func (m *memSources) DeleteSandboxSource(_ context.Context, id string, _ time.Time) (bool, error) {
	_, ok := m.kept[id]
	delete(m.kept, id)
	return ok, nil
}

type entry struct {
	name, body, link string
	typ              byte
}

func githubArchive(t *testing.T, entries ...entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeXGlobalHeader, Name: "pax_global_header", PAXRecords: map[string]string{"comment": commit}}); err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		hdr := &tar.Header{Name: e.name, Typeflag: e.typ, Mode: 0o644, Size: int64(len(e.body)), Linkname: e.link}
		if e.typ != tar.TypeReg {
			hdr.Size = 0
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if e.typ == tar.TypeReg {
			if _, err := tw.Write([]byte(e.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := errors.Join(tw.Close(), gz.Close()); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func archiveNames(t *testing.T, r io.Reader) map[string]string {
	t.Helper()
	zr, err := gzip.NewReader(r)
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(zr)
	out := map[string]string{}
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(tr)
		out[hdr.Name] = string(body) + hdr.Linkname
	}
}

func sourceClaim(ref string) agentstore.SandboxClaim {
	return agentstore.SandboxClaim{ID: "sbx-1", AccountID: "11111111-2222-3333-4444-555555555555", Plan: "pro", LeaseToken: "tok",
		Source: &agentstore.SandboxSource{Repository: "acme/app", Ref: ref, InstallationID: 42}}
}

func sandboxSources(t *testing.T, src agentd.SourceFetcher) (*agentd.SandboxSources, *memSources, storage.StorageBackend) {
	t.Helper()
	backend, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mem := &memSources{kept: map[string]agentstore.StoredSandboxSource{}, used: map[string]time.Time{}, commits: map[string]string{}}
	return &agentd.SandboxSources{Source: src, Storage: backend, Store: mem, TempDir: t.TempDir()}, mem, backend
}

func TestSandboxSourceIsRewrittenAndKept(t *testing.T) {
	archive := githubArchive(t,
		entry{name: "acme-app-0123456/", typ: tar.TypeDir},
		entry{name: "acme-app-0123456/main.go", body: "package main\n", typ: tar.TypeReg},
		entry{name: "acme-app-0123456/docs/", typ: tar.TypeDir},
		entry{name: "acme-app-0123456/docs/README", body: "hi", typ: tar.TypeReg},
		entry{name: "acme-app-0123456/link", link: "main.go", typ: tar.TypeSymlink},
		entry{name: "acme-app-0123456/../escape", body: "no", typ: tar.TypeReg},
		entry{name: "acme-app-0123456/dev", typ: tar.TypeChar},
	)
	source := &refSource{archive: archive}
	c, mem, backend := sandboxSources(t, source)
	ctx := context.Background()
	key, err := c.Prepare(ctx, sourceClaim("main"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(key, "agents/workspaces/"+sourceClaim("").AccountID+"/sources/42/") || !strings.HasSuffix(key, "/"+commit+".tar.gz") ||
		mem.commits["sbx-1"] != commit {
		t.Fatalf("key %q, commits %v", key, mem.commits)
	}
	r, err := backend.Get(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	names := archiveNames(t, r)
	_ = r.Close()
	got := make([]string, 0, len(names))
	for n := range names {
		got = append(got, n)
	}
	sort.Strings(got)
	if want := []string{"docs/", "docs/README", "link", "main.go"}; !slices.Equal(got, want) || names["main.go"] != "package main\n" || names["link"] != "main.go" {
		t.Fatalf("archive = %v (%v), want %v", got, names, want)
	}
	// The commit is kept: naming it again skips GitHub.
	if again, err := c.Prepare(ctx, sourceClaim(commit)); err != nil || again != key || len(source.refs) != 1 {
		t.Fatalf("second prepare %q %v, fetches %v", again, err, source.refs)
	}
}

func TestSandboxSourceRefusals(t *testing.T) {
	for _, tc := range []struct {
		name    string
		archive []byte
		code    string
	}{
		{"not gzip", []byte("not an archive"), "source_failed"},
		{"no files", githubArchive(t, entry{name: "acme-app-0123456/", typ: tar.TypeDir}, entry{name: "top-level-only", body: "x", typ: tar.TypeReg}), "source_failed"},
	} {
		c, _, _ := sandboxSources(t, &refSource{archive: tc.archive})
		_, err := c.Prepare(context.Background(), sourceClaim("main"))
		var final *agentd.CheckoutError
		if !errors.As(err, &final) || final.Code != tc.code {
			t.Errorf("%s: prepare = %v, want %s", tc.name, err, tc.code)
		}
	}
}

func TestSandboxSourceSweep(t *testing.T) {
	c, mem, backend := sandboxSources(t, &refSource{archive: githubArchive(t, entry{name: "r/a", body: "a", typ: tar.TypeReg})})
	ctx := context.Background()
	key, err := c.Prepare(ctx, sourceClaim("main"))
	if err != nil {
		t.Fatal(err)
	}
	if n, err := c.Sweep(ctx, time.Now()); err != nil || n != 1 || len(mem.kept) != 0 {
		t.Fatalf("sweep = %d %v, kept %v", n, err, mem.kept)
	}
	if _, err := backend.Get(ctx, key); err == nil {
		t.Fatal("the swept archive is still stored")
	}
}
