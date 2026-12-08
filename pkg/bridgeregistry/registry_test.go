package bridgeregistry

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func entry(root, instance, gen, wake string) Entry {
	dir := filepath.Join(root, gen)
	return Entry{
		Format: FormatVersion, Instance: instance, WakeID: wake, AppID: "app-1",
		Generation: gen, Socket: filepath.Join(dir, "http.sock"), Control: filepath.Join(dir, "http.sock.control"),
		HTTPPort: 8080, BridgeUID: 30001, BridgeVersion: "test", Protocol: Protocol,
		Unit: "faas-ibridge-" + instance + "-0a0b0c0d.service",
	}
}

func newTestWriter(t *testing.T) (*Writer, string) {
	t.Helper()
	root := t.TempDir()
	w := NewWriter(root, -1)
	return w, root
}

// With a group, both the instance directory and the entry file get it, so
// forwardd reads entries through its group (connection-survival ADR §6).
func TestPutGivesDirectoryAndEntryTheGroup(t *testing.T) {
	root := t.TempDir()
	w := NewWriter(root, 4242)
	chowned := map[string]int{}
	w.chown = func(path string, _, gid int) error {
		chowned[filepath.Base(path)] = gid
		return nil
	}
	if err := w.Put(entry(root, "inst-1", "inst-1-1-1", "wake-a")); err != nil {
		t.Fatal(err)
	}
	if chowned["inst-1"] != 4242 {
		t.Fatalf("instance directory not given the group: %v", chowned)
	}
	files := 0
	for name, gid := range chowned {
		if name != "inst-1" && gid == 4242 {
			files++
		}
	}
	if files != 1 {
		t.Fatalf("entry file not given the group: %v", chowned)
	}
}

func TestPutThenResolve(t *testing.T) {
	w, root := newTestWriter(t)
	e := entry(root, "inst-1", "inst-1-10-1", "wake-a")
	if err := w.Put(e); err != nil {
		t.Fatal(err)
	}
	got, err := Resolve(root, "inst-1", "wake-a")
	if err != nil || got != e {
		t.Fatalf("Resolve = %+v, %v; want %+v", got, err, e)
	}
	info, err := os.Stat(filepath.Join(root, "inst-1"))
	if err != nil || info.Mode().Perm() != 0o750 {
		t.Fatalf("instance directory mode %v, %v; want 0750", info.Mode().Perm(), err)
	}
	for _, miss := range [][2]string{{"inst-1", "wake-b"}, {"inst-2", "wake-a"}, {"../inst-1", "wake-a"}, {"inst-1", ""}} {
		if _, err := Resolve(root, miss[0], miss[1]); !errors.Is(err, ErrNotFound) {
			t.Fatalf("Resolve(%q, %q) = %v, want ErrNotFound", miss[0], miss[1], err)
		}
	}
}

// A new generation takes over serving and its predecessor's file goes.
func TestPutNewGenerationReplacesServing(t *testing.T) {
	w, root := newTestWriter(t)
	if err := w.Put(entry(root, "inst-1", "inst-1-10-1", "wake-a")); err != nil {
		t.Fatal(err)
	}
	next := entry(root, "inst-1", "inst-1-11-2", "wake-b")
	if err := w.Put(next); err != nil {
		t.Fatal(err)
	}
	if got, err := Resolve(root, "inst-1", "wake-b"); err != nil || got.Generation != next.Generation {
		t.Fatalf("Resolve after a new generation = %+v, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(root, "inst-1", "inst-1-10-1.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("old generation file: %v, want gone", err)
	}
	if cur, ok := w.Current("inst-1"); !ok || cur != next {
		t.Fatalf("Current = %+v, %v", cur, ok)
	}
}

func TestValidateRejectsForeignPaths(t *testing.T) {
	root := "/run/faas-ibridge"
	good := entry(root, "inst-1", "inst-1-10-1", "w")
	if err := good.Validate(root); err != nil {
		t.Fatalf("a good entry: %v", err)
	}
	for name, mutate := range map[string]func(*Entry){
		"socket outside its generation": func(e *Entry) { e.Socket = "/run/faas-ibridge/inst-2-1-1/http.sock" },
		"socket traversal":              func(e *Entry) { e.Socket = "/run/faas-ibridge/inst-1-10-1/../inst-2-1-1/http.sock" },
		"control elsewhere":             func(e *Entry) { e.Control = "/tmp/control.sock" },
		"another instance's generation": func(e *Entry) { e.Generation = "inst-2-10-1" },
		"generation with a slash":       func(e *Entry) { e.Generation = "inst-1-1/x" },
		"no wake id":                    func(e *Entry) { e.WakeID = "" },
		"root uid":                      func(e *Entry) { e.BridgeUID = 0 },
		"newer format":                  func(e *Entry) { e.Format = FormatVersion + 1 },
		"no socket":                     func(e *Entry) { e.Socket = "" },
	} {
		e := good
		mutate(&e)
		if err := e.Validate(root); err == nil {
			t.Errorf("%s: Validate accepted %+v", name, e)
		}
	}
}

// A serving link that leaves the instance directory is refused.
func TestResolveRefusesAnEscapingLink(t *testing.T) {
	w, root := newTestWriter(t)
	if err := w.Put(entry(root, "inst-1", "inst-1-10-1", "wake-a")); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "inst-1", ServingLink)
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../inst-2/x.json", link); err != nil {
		t.Fatal(err)
	}
	if _, err := Resolve(root, "inst-1", "wake-a"); err == nil || errors.Is(err, ErrNotFound) {
		t.Fatalf("Resolve through an escaping link = %v, want an error", err)
	}
}

func TestInstancesSkipsSocketDirectoriesAndRemove(t *testing.T) {
	w, root := newTestWriter(t)
	if err := os.Mkdir(filepath.Join(root, "inst-1-10-1"), 0o700); err != nil { // a bridge socket directory
		t.Fatal(err)
	}
	if err := w.Put(entry(root, "inst-1", "inst-1-10-1", "wake-a")); err != nil {
		t.Fatal(err)
	}
	got, err := w.Instances()
	if err != nil || len(got) != 1 || got[0] != "inst-1" {
		t.Fatalf("Instances = %v, %v; want [inst-1]", got, err)
	}
	if err := w.Remove("inst-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := Resolve(root, "inst-1", "wake-a"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Resolve after Remove = %v, want ErrNotFound", err)
	}
	if _, err := os.Stat(filepath.Join(root, "inst-1-10-1")); err != nil {
		t.Fatalf("Remove touched the socket directory: %v", err)
	}
}
