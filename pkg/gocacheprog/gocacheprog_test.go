// adr: 20270101141700 — the go command's cache helper.
package gocacheprog

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeRemote struct {
	mu      sync.Mutex
	files   map[string]string // key → output ID + body
	gets    int
	puts    int
	fail    error
	putFail error
}

func (f *fakeRemote) Get(_ context.Context, key string) (io.ReadCloser, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.gets++
	if f.fail != nil {
		return nil, "", f.fail
	}
	v, ok := f.files[key]
	if !ok {
		return nil, "", ErrMiss
	}
	return io.NopCloser(strings.NewReader(v[64:])), v[:64], nil
}

func (f *fakeRemote) Put(_ context.Context, key, outputID string, body io.Reader, _ int64) error {
	b, _ := io.ReadAll(body)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.puts++
	if f.putFail != nil {
		return f.putFail
	}
	f.files[key] = outputID + string(b)
	return nil
}

func id(s string) []byte { h := sha256.Sum256([]byte(s)); return h[:] }

func get(action string) request { return request{Command: "get", ActionID: id(action)} }

func put(action, body string) request {
	return request{Command: "put", ActionID: id(action), OutputID: id(body), BodySize: int64(len(body))}
}

// run plays one go command: each request waits for its answer.
func run(t *testing.T, dir string, remote Remote, warn func(string), reqs ...request) []response {
	t.Helper()
	h, err := New(dir, remote, 1<<20, warn)
	if err != nil {
		t.Fatal(err)
	}
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	done := make(chan error, 1)
	go func() { done <- h.Serve(t.Context(), inR, outW); _ = outW.Close() }()
	dec := json.NewDecoder(outR)
	var hello response
	if err := dec.Decode(&hello); err != nil || len(hello.KnownCommands) != 3 {
		t.Fatalf("hello: %+v, %v", hello, err)
	}
	var out []response
	for i, req := range append(reqs, request{Command: "close"}) {
		req.ID = int64(i + 1)
		line, _ := json.Marshal(req)
		line = append(line, "\n\n"...) // as the go command writes it
		if req.BodySize > 0 {
			line = append(line, '"')
			line = base64.StdEncoding.AppendEncode(line, []byte(bodies[hex.EncodeToString(req.OutputID)]))
			line = append(line, "\"\n"...)
		}
		if _, err := inW.Write(line); err != nil {
			t.Fatal(err)
		}
		var resp response
		if err := dec.Decode(&resp); err != nil || resp.ID != req.ID {
			t.Fatalf("answer to %+v: %+v, %v", req, resp, err)
		}
		out = append(out, resp)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	return out
}

var (
	long   = strings.Repeat("0123456789", 20_000)
	bodies = map[string]string{hex.EncodeToString(id("object")): "object", hex.EncodeToString(id(long)): long}
)

func wantHit(t *testing.T, resp response, body string) {
	t.Helper()
	got, err := os.ReadFile(resp.DiskPath)
	if resp.Miss || resp.Err != "" || err != nil || string(got) != body || resp.Size != int64(len(body)) || !bytes.Equal(resp.OutputID, id(body)) || resp.Time == nil {
		t.Errorf("want a hit of %d bytes: %+v, %v", len(body), resp, err)
	}
}

func noWarning(t *testing.T) func(string) { return func(s string) { t.Errorf("warned: %s", s) } }

func TestOneMachineReusesAnothersResults(t *testing.T) {
	remote := &fakeRemote{files: map[string]string{}}
	first, second := t.TempDir(), t.TempDir()
	got := run(t, first, remote, noWarning(t), get("a"), put("a", "object"), put("b", long), put("c", ""), get("a"))
	if !got[0].Miss || got[1].DiskPath == "" || got[3].Err != "" {
		t.Fatalf("first build: %+v", got)
	}
	wantHit(t, got[4], "object")
	if len(remote.files) != 3 {
		t.Fatalf("closing did not wait for the uploads: %d files", len(remote.files))
	}
	got = run(t, second, remote, noWarning(t), get("a"), get("b"), get("c"), get("d"))
	wantHit(t, got[0], "object")
	wantHit(t, got[1], long)
	wantHit(t, got[2], "")
	if !got[3].Miss {
		t.Error("found what nobody stored")
	}
	before := remote.gets
	wantHit(t, run(t, second, remote, noWarning(t), get("a"))[0], "object")
	if remote.gets != before {
		t.Error("asked the remote for a file on disk")
	}
}

func TestDamagedFilesAreMisses(t *testing.T) {
	action := hex.EncodeToString(id("a"))
	dir := t.TempDir()
	remote := &fakeRemote{files: map[string]string{action: hex.EncodeToString(id("object")) + "obj"}}
	got := run(t, dir, remote, noWarning(t), get("a"), put("a", "object"))
	if !got[0].Miss {
		t.Fatal("used a cut-off download")
	}
	if err := os.WriteFile(got[1].DiskPath, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := run(t, dir, nil, noWarning(t), get("a")); !got[0].Miss {
		t.Fatal("used a damaged file")
	}
}

func TestBuildsGoOnWithoutTheRemote(t *testing.T) {
	remote := &fakeRemote{fail: errors.New("no route to host")}
	warnings := 0
	var reqs []request
	for i := range 10 {
		reqs = append(reqs, get(fmt.Sprint(i)))
	}
	got := run(t, t.TempDir(), remote, func(string) { warnings++ }, append(reqs, put("a", "object"), get("a"))...)
	wantHit(t, got[11], "object")
	if remote.gets != maxFailures || remote.puts != 0 || warnings != 1 {
		t.Errorf("%d gets, %d puts, %d warnings after the remote failed", remote.gets, remote.puts, warnings)
	}
}

func TestReadOnlyRemoteStillServes(t *testing.T) {
	remote := &fakeRemote{files: map[string]string{hex.EncodeToString(id("b")): hex.EncodeToString(id(long)) + long}, putFail: ErrReadOnly}
	got := run(t, t.TempDir(), remote, noWarning(t), put("a", "object"), get("b"))
	wantHit(t, got[1], long)
}

func TestTrimRemovesOnlyUnusedFiles(t *testing.T) {
	d, err := openDisk(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for body, age := range map[string]time.Duration{"old": keepUnused + time.Hour, "new": time.Hour} {
		action, output := hex.EncodeToString(id("action "+body)), hex.EncodeToString(id(body))
		if _, err := d.store(action, output, strings.NewReader(body), -1); err != nil {
			t.Fatal(err)
		}
		for _, p := range []string{d.path("a", action), d.object(output)} {
			if err := os.Chtimes(p, now.Add(-age), now.Add(-age)); err != nil {
				t.Fatal(err)
			}
		}
	}
	d.trim(now)
	_, oldThere := d.find(hex.EncodeToString(id("action old")))
	_, newThere := d.find(hex.EncodeToString(id("action new")))
	if oldThere || !newThere {
		t.Errorf("after trim: old %v, new %v", oldThere, newThere)
	}
}
