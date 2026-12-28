// adr: 20261223120000
package agentimage

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"strings"
	"testing"
	"time"
)

type entry struct {
	name, body, link string
	mode             int64
	kind             byte
}

func archive(t *testing.T, entries ...entry) *bytes.Reader {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	for i, e := range entries {
		kind, mode := e.kind, e.mode
		if kind == 0 {
			kind = tar.TypeReg
		}
		if mode == 0 {
			mode = 0o644
		}
		h := &tar.Header{Typeflag: kind, Name: e.name, Linkname: e.link, Mode: mode, Size: int64(len(e.body)), ModTime: time.Unix(int64(i), 0)}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(e.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(tw.Close(), zw.Close()); err != nil {
		t.Fatal(err)
	}
	return bytes.NewReader(buf.Bytes())
}

func one(t *testing.T, dir string, entries ...entry) string {
	t.Helper()
	got, err := ContextDigests(archive(t, entries...), []string{dir})
	if err != nil {
		t.Fatal(err)
	}
	if !ValidDigest(got[dir]) {
		t.Fatalf("digest %q", got[dir])
	}
	return got[dir]
}

func TestContextDigestNamesTheContent(t *testing.T) {
	docker, script := entry{name: "a/Dockerfile", body: "FROM x"}, entry{name: "a/run.sh", body: "echo", mode: 0o755}
	base := one(t, "a", docker, script)
	same := map[string]string{
		"order and other files": one(t, "a", script, entry{name: "b/x", body: "1"}, docker, entry{name: "ab/x", body: "2"}),
		"./ names":              one(t, "a", entry{name: "./a/Dockerfile", body: "FROM x"}, entry{name: "./a/run.sh", body: "echo", mode: 0o700}),
		"directories":           one(t, "a", entry{name: "a/", kind: tar.TypeDir, mode: 0o755}, docker, script),
		"packed on its own":     one(t, ".", entry{name: "Dockerfile", body: "FROM x"}, entry{name: "run.sh", body: "echo", mode: 0o755}),
	}
	for name, got := range same {
		if got != base {
			t.Errorf("%s changed the digest", name)
		}
	}
	different := map[string]string{
		"content":    one(t, "a", docker, entry{name: "a/run.sh", body: "echo 2", mode: 0o755}),
		"executable": one(t, "a", docker, entry{name: "a/run.sh", body: "echo"}),
		"name":       one(t, "a", docker, entry{name: "a/run2.sh", body: "echo", mode: 0o755}),
		"link":       one(t, "a", docker, script, entry{name: "a/l", kind: tar.TypeSymlink, link: "run.sh"}),
	}
	for name, got := range different {
		if got == base {
			t.Errorf("%s did not change the digest", name)
		}
	}
}

func TestContextDigestNeedsADockerfile(t *testing.T) {
	for name, e := range map[string]entry{
		"none":         {name: "a/x", body: "1"},
		"in a folder":  {name: "a/b/Dockerfile", body: "FROM x"},
		"a link":       {name: "a/Dockerfile", kind: tar.TypeSymlink, link: "x"},
		"another tree": {name: "Dockerfile", body: "FROM x"},
	} {
		if _, err := ContextDigests(archive(t, e), []string{"a"}); !errors.Is(err, ErrNoDockerfile) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if _, err := ContextDigests(strings.NewReader("no gzip"), []string{"."}); err == nil {
		t.Error("a broken archive was accepted")
	}
}

func TestRef(t *testing.T) {
	digest := strings.Repeat("a", 64)
	if got, ok := Digest(Ref(digest)); !ok || got != digest {
		t.Fatalf("Digest(Ref) = %q, %t", got, ok)
	}
	for _, ref := range []string{"", digest, "ghcr.io/acme/agent:1", "build:sha256:abc", Ref(strings.ToUpper(digest))} {
		if _, ok := Digest(ref); ok {
			t.Errorf("%q was taken for a built image", ref)
		}
	}
}
