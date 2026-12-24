package wsync

// adr: 20261218140941 amendment 3 — Preserve sees what a sync replaces
// before anything changes, and its error stops the sync.

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestApplyPreserve(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{"edit": "old", "gone": "bye", "same": "same"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	src := t.TempDir()
	for name, body := range map[string]string{"edit": "new", "added": "a"} {
		if err := os.WriteFile(filepath.Join(src, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	root, from := openRoot(t, dir), openRoot(t, src)
	versions := func(r *os.Root) Index {
		res, err := Scan(context.Background(), r, ".", ScanOptions{Matcher: &Matcher{}})
		if err != nil {
			t.Fatal(err)
		}
		return NewIndex(res.Entries)
	}
	before, sent := versions(root), versions(from)
	edit, added := sent["edit"], sent["added"]
	oldEdit, gone := before["edit"], before["gone"]
	ops := []Op{{Kind: OpPut, Path: "edit", Entry: edit, Base: oldEdit.Version()}, {Kind: OpPut, Path: "added", Entry: added, Base: Absent},
		{Kind: OpDelete, Path: "gone", Base: gone.Version()}}
	apply := func(preserve func([]Replaced) error) (ApplyResult, error) {
		var buf bytes.Buffer
		if err := WriteStream(&buf, from, ops, false); err != nil {
			t.Fatal(err)
		}
		return Apply(context.Background(), root, ".", &buf, ApplyOptions{StagingDir: StagingPrefix + "0", MaxEntries: 10, MaxBytes: 1 << 20, Preserve: preserve})
	}
	stop := errors.New("no space")
	if _, err := apply(func([]Replaced) error { return stop }); !errors.Is(err, stop) || !reflect.DeepEqual(versions(root), before) {
		t.Fatalf("err %v; the tree changed after a failed Preserve", err)
	}
	var got []Replaced
	res, err := apply(func(r []Replaced) error { got = r; return nil })
	want := []Replaced{{Entry: oldEdit, Now: edit.Version()}, {Entry: gone, Now: Absent}}
	if err != nil || !res.Applied || !reflect.DeepEqual(got, want) {
		t.Fatalf("applied %+v %v, preserved %+v, want %+v", res, err, got, want)
	}
}
