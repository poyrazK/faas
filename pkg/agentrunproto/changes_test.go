// adr: 20261224190100
package agentrunproto_test

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
)

var changeLimits = agentrunproto.Changes{MaxFiles: 20, MaxBytes: 1 << 10}

// checkedOut unpacks a repository and keeps its baseline.
func checkedOut(t *testing.T) (string, agentrunproto.CheckoutBaseline) {
	t.Helper()
	drive, checkout := inputImage(t, commitArchive(t,
		entry{name: "r/", typ: tar.TypeDir},
		entry{name: "r/.gitignore", body: "node_modules/\n*.log\n", typ: tar.TypeReg, mode: 0o644},
		entry{name: "r/README.md", body: "hello", typ: tar.TypeReg, mode: 0o644},
		entry{name: "r/kept.log", body: "tracked", typ: tar.TypeReg, mode: 0o644},
		entry{name: "r/bin/run", body: "#!/bin/sh", typ: tar.TypeReg, mode: 0o644},
		entry{name: "r/old/gone.txt", body: "bye", typ: tar.TypeReg, mode: 0o644},
		entry{name: "r/link", link: "README.md", typ: tar.TypeSymlink},
	))
	archive, err := agentrunproto.OpenInputArchive(drive, checkout)
	if err != nil {
		t.Fatal(err)
	}
	dir, base := filepath.Join(t.TempDir(), "repo"), agentrunproto.CheckoutBaseline{}
	if err := agentrunproto.ExtractCheckoutWithBaseline(archive, dir, checkout, base); err != nil {
		t.Fatal(err)
	}
	return dir, base
}

func collect(t *testing.T, dir string, base agentrunproto.CheckoutBaseline, limits agentrunproto.Changes) agentrunproto.RepositoryChanges {
	t.Helper()
	got, err := agentrunproto.CollectChanges(context.Background(), dir, base, limits)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestCollectChanges(t *testing.T) {
	dir, base := checkedOut(t)
	if got := collect(t, dir, base, changeLimits); len(got.Files) != 0 || got.Error != "" {
		t.Fatalf("an untouched checkout changed: %+v", got)
	}
	do := func(errs ...error) {
		t.Helper()
		if err := errors.Join(errs...); err != nil {
			t.Fatal(err)
		}
	}
	write := func(name, body string) error {
		p := filepath.Join(dir, name)
		return errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, []byte(body), 0o644))
	}
	do(write("README.md", "hello there"), write("kept.log", "tracked, changed"), write("new/a.txt", "a"),
		write("node_modules/x/index.js", "x"), write("debug.log", "x"), os.Chmod(filepath.Join(dir, "bin/run"), 0o755),
		os.RemoveAll(filepath.Join(dir, "old")), os.Remove(filepath.Join(dir, "link")),
		os.Symlink("/etc/passwd", filepath.Join(dir, "link")), write("img.bin", "\xff\x00"))
	want := map[string]agentrunproto.RepositoryChange{
		"README.md":    {Mode: agentrunproto.ModeFile, Content: []byte("hello there")},
		"kept.log":     {Mode: agentrunproto.ModeFile, Content: []byte("tracked, changed")}, // ignored, but tracked
		"bin/run":      {Mode: agentrunproto.ModeExecutable, Content: []byte("#!/bin/sh")},
		"old/gone.txt": {Deleted: true},
		"link":         {Mode: agentrunproto.ModeSymlink, Content: []byte("/etc/passwd")}, // never followed
		"new/a.txt":    {Mode: agentrunproto.ModeFile, Content: []byte("a")},
		"img.bin":      {Mode: agentrunproto.ModeFile, Content: []byte("\xff\x00")},
	}
	got := collect(t, dir, base, changeLimits)
	names := []string{}
	for _, f := range got.Files {
		names = append(names, f.Path)
		w := want[f.Path]
		if f.Mode != w.Mode || f.Deleted != w.Deleted || !bytes.Equal(f.Content, w.Content) {
			t.Errorf("%s: %+v, want %+v", f.Path, f, w)
		}
	}
	slices.Sort(names)
	if !slices.Equal(names, slices.Sorted(maps.Keys(want))) {
		t.Fatalf("changed files %v", names)
	}

	for name, limits := range map[string]agentrunproto.Changes{"files": {MaxFiles: 2, MaxBytes: 1 << 10}, "bytes": {MaxFiles: 20, MaxBytes: 12}} {
		if got := collect(t, dir, base, limits); len(got.Files) != 0 || !strings.Contains(got.Error, "more than") {
			t.Errorf("over the %s limit: %+v", name, got)
		}
	}
}

func TestBaselineRoundTrip(t *testing.T) {
	_, base := checkedOut(t)
	var buf bytes.Buffer
	if err := agentrunproto.WriteBaseline(&buf, base); err != nil {
		t.Fatal(err)
	}
	got, err := agentrunproto.ReadBaseline(&buf)
	if err != nil || len(got) != 6 || !maps.Equal(got, base) {
		t.Fatalf("baseline %v %v", got, err)
	}
	for _, bad := range []string{`{"../x":"100644:ab"}`, `{"/etc/passwd":"x"}`, `[]`, ``} {
		if _, err := agentrunproto.ReadBaseline(strings.NewReader(bad)); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestRepairAndChangesValidation(t *testing.T) {
	schema := json.RawMessage(`{"type":"object"}`)
	_, checkout := inputImage(t, commitArchive(t, entry{name: "r/a", body: "a", typ: tar.TypeReg, mode: 0o644}))
	for name, tc := range map[string]struct {
		repair  *agentrunproto.Repair
		changes *agentrunproto.Changes
		ok      bool
	}{
		"both":           {&agentrunproto.Repair{Schema: schema, Command: []string{"codex", "{prompt}"}}, &agentrunproto.Changes{MaxFiles: 1, MaxBytes: 1}, true},
		"no prompt":      {&agentrunproto.Repair{Schema: schema, Command: []string{"codex"}}, nil, false},
		"no command":     {&agentrunproto.Repair{Schema: schema}, nil, false},
		"no schema":      {&agentrunproto.Repair{Command: []string{"codex", "{prompt}"}}, nil, false},
		"large schema":   {&agentrunproto.Repair{Schema: json.RawMessage(`{"a":"` + strings.Repeat("x", api.AgentResultSchemaMaxBytes) + `"}`), Command: []string{"codex", "{prompt}"}}, nil, false},
		"own timeout":    {&agentrunproto.Repair{Schema: schema, Command: []string{"codex", "{prompt}"}, TimeoutSec: 5}, nil, true},
		"long timeout":   {&agentrunproto.Repair{Schema: schema, Command: []string{"codex", "{prompt}"}, TimeoutSec: agentrunproto.MaxTimeoutSec + 1}, nil, false},
		"no change size": {nil, &agentrunproto.Changes{MaxFiles: 1}, false},
		"many changes":   {nil, &agentrunproto.Changes{MaxFiles: api.AgentRepositoryChangesMaxFiles + 1, MaxBytes: 1}, false},
	} {
		req := agentrunproto.Request{Version: agentrunproto.Version, RunID: "r", Command: []string{"true"}, TimeoutSec: 5,
			MaxLogBytes: 1024, MaxResultBytes: 64, MaxOutputFiles: 2, MaxOutputBytes: 16, Repair: tc.repair, Changes: tc.changes}
		if tc.changes != nil { // there are none without a repository
			if req.Validate() == nil {
				t.Errorf("%s: changes without a checkout", name)
			}
			req.Checkout = &checkout
		}
		if err := req.Validate(); (err == nil) != tc.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
	argv := agentrunproto.Repair{Command: []string{"a", "{prompt}", "x{prompt}"}}.Argv("fix; it")
	if !slices.Equal(argv, []string{"a", "fix; it", "x{prompt}"}) {
		t.Fatalf("argv %q", argv)
	}
}

// A tracked file behind a link, or below a file, is gone from the checkout,
// also when the link leads to a file of that name.
func TestCollectChangesOfAReplacedDirectory(t *testing.T) {
	for name, replace := range map[string]func(old string) error{
		"by a link": func(old string) error {
			other := filepath.Join(filepath.Dir(old), "other")
			return errors.Join(os.Mkdir(other, 0o755), os.WriteFile(filepath.Join(other, "gone.txt"), []byte("else"), 0o644), os.Symlink("other", old))
		},
		"by a file": func(old string) error { return os.WriteFile(old, []byte("file"), 0o644) },
	} {
		dir, base := checkedOut(t)
		old := filepath.Join(dir, "old")
		if err := errors.Join(os.RemoveAll(old), replace(old)); err != nil {
			t.Fatal(err)
		}
		got := map[string]bool{}
		for _, f := range collect(t, dir, base, changeLimits).Files {
			got[f.Path] = f.Deleted
		}
		if deleted, ok := got["old/gone.txt"]; !ok || !deleted {
			t.Errorf("%s: the file below it is not deleted: %v", name, got)
		}
		if deleted, ok := got["old"]; !ok || deleted {
			t.Errorf("%s: the replacement is missing: %v", name, got)
		}
	}
}
