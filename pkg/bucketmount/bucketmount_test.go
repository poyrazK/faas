package bucketmount_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/bucketmount"
	"github.com/onebox-faas/faas/pkg/bucketmount/bucketmounttest"
)

func newClient(t *testing.T, g http.Handler) *bucketmount.Client {
	t.Helper()
	srv := httptest.NewServer(g)
	t.Cleanup(srv.Close)
	return bucketmount.NewClient(0, 16, func(ctx context.Context) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", srv.Listener.Addr().String())
	})
}

func random(n int) []byte {
	r := rand.NewChaCha8([32]byte{1})
	b := make([]byte, n)
	_, _ = r.Read(b)
	return b
}

func names(t *testing.T, tree *bucketmount.Tree, dir string) []string {
	t.Helper()
	var out []string
	for l := tree.List(dir); ; {
		e, ok, err := l.Next(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			slices.Sort(out)
			return out
		}
		if e.Dir {
			e.Name += "/"
		}
		out = append(out, e.Name)
	}
}

func TestTreeShowsKeysAsFiles(t *testing.T) {
	g := &bucketmounttest.Gateway{Prefix: "tenant one/"}
	for _, key := range []string{"a.txt", "dir/b.txt", "dir/deep/c", "dir/", "both", "both/x", "sp ace+plus%/ü.txt", "x//y", "./z", "../up", strings.Repeat("n", 256)} {
		g.Put(key, []byte(key))
	}
	tree := bucketmount.NewTree(newClient(t, g))
	if got, want := names(t, tree, ""), []string{"a.txt", "both/", "dir/", "sp ace+plus%/", "x/"}; !slices.Equal(got, want) {
		t.Errorf("root: %q, want %q", got, want)
	}
	if got, want := names(t, tree, "dir/"), []string{"b.txt", "deep/"}; !slices.Equal(got, want) {
		t.Errorf("dir: %q, want %q", got, want)
	}
	if got, want := names(t, tree, "sp ace+plus%/"), []string{"ü.txt"}; !slices.Equal(got, want) {
		t.Errorf("odd names: %q, want %q", got, want)
	}
	if e, err := tree.Lookup(t.Context(), "", "both"); err != nil || !e.Dir {
		t.Errorf("a directory hides the object of its name: %+v, %v", e, err)
	}
	for _, name := range []string{"..", ".", "missing", ""} {
		if _, err := tree.Lookup(t.Context(), "", name); !errors.Is(err, bucketmount.ErrNotFound) {
			t.Errorf("lookup %q: %v", name, err)
		}
	}
}

func TestLookupUsesOneListingForASmallDirectory(t *testing.T) {
	g := &bucketmounttest.Gateway{}
	for i := range 50 {
		g.Put(fmt.Sprintf("d/%02d", i), []byte("x"))
	}
	tree := bucketmount.NewTree(newClient(t, g))
	for i := range 60 {
		_, err := tree.Lookup(t.Context(), "d/", fmt.Sprintf("%02d", i))
		if (err == nil) != (i < 50) {
			t.Fatalf("lookup %d: %v", i, err)
		}
	}
	if got := g.Requests(); len(got) != 1 {
		t.Fatalf("60 lookups made %d requests: %q", len(got), got)
	}
}

func TestLargeDirectory(t *testing.T) {
	g := &bucketmounttest.Gateway{}
	for i := range 2500 {
		g.Put(fmt.Sprintf("%05d", i), []byte("x"))
	}
	// Sorts "zz", "zz-", "zz/": the object comes long before the directory.
	g.Put("00001/in", []byte("x"))
	client := newClient(t, g)
	tree := bucketmount.NewTree(client)
	for name, want := range map[string]error{"02400": nil, "09999": bucketmount.ErrNotFound} {
		if _, err := tree.Lookup(t.Context(), "", name); !errors.Is(err, want) {
			t.Errorf("lookup %s: %v, want %v", name, err, want)
		}
	}
	if e, err := tree.Lookup(t.Context(), "", "00001"); err != nil || !e.Dir {
		t.Errorf("lookup of a name that is both: %+v, %v", e, err)
	}
	g.Requests()
	if got := names(t, tree, ""); len(got) != 2500 {
		t.Errorf("listed %d names", len(got))
	}
	if got := g.Requests(); len(got) != 3 {
		t.Errorf("listing made %d requests: %q", len(got), got)
	}
	// All of it is known now.
	if _, err := tree.Lookup(t.Context(), "", "09999"); !errors.Is(err, bucketmount.ErrNotFound) || len(g.Requests()) != 0 {
		t.Errorf("lookup after a whole listing asked again: %v", err)
	}
}

// The kernel looks up every name a listing gives it: that must not cost
// requests of its own.
func TestLookupsDuringAListingAskNothing(t *testing.T) {
	g := &bucketmounttest.Gateway{}
	for i := range 3500 {
		g.Put(fmt.Sprintf("%05d", i), []byte("x"))
	}
	tree := bucketmount.NewTree(newClient(t, g))
	n := 0
	for l := tree.List(""); ; n++ {
		e, ok, err := l.Next(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			break
		}
		if got, err := tree.Lookup(t.Context(), "", e.Name); err != nil || got.Dir {
			t.Fatalf("lookup %s: %+v, %v", e.Name, got, err)
		}
	}
	if got := g.Requests(); n != 3500 || len(got) != 4 {
		t.Errorf("%d names took %d requests", n, len(got))
	}
}

func lookup(t *testing.T, client *bucketmount.Client, key string) bucketmount.Object {
	t.Helper()
	page, err := client.List(t.Context(), key, false, "", 1)
	if err != nil || len(page.Objects) != 1 {
		t.Fatalf("find %s: %+v, %v", key, page, err)
	}
	return page.Objects[0]
}

func TestReaderReadsSequentiallyAndAtRandom(t *testing.T) {
	g := &bucketmounttest.Gateway{}
	body := random(37<<20 + 123)
	g.Put("big", body)
	client := newClient(t, g)
	r := bucketmount.NewReader(client, bucketmount.NewMemory(), lookup(t, client, "big"))
	defer r.Close()
	if err := r.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	got, buf := bytes.Buffer{}, make([]byte, 128<<10)
	for off := int64(0); ; {
		n, err := r.ReadAt(t.Context(), buf, off)
		if err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			break
		}
		got.Write(buf[:n])
		off += int64(n)
	}
	if !bytes.Equal(got.Bytes(), body) {
		t.Fatal("sequential read differs")
	}
	if n := len(g.Requests()); n > 14 {
		t.Errorf("a sequential read of 37 MiB made %d requests", n)
	}
	var wg sync.WaitGroup
	for w := range 8 {
		wg.Go(func() {
			rnd := rand.New(rand.NewPCG(uint64(w), 1)) //nolint:gosec // G404: test offsets
			buf := make([]byte, 64<<10)
			for range 20 {
				off := rnd.Int64N(int64(len(body)))
				n, err := r.ReadAt(t.Context(), buf, off)
				if err != nil || !bytes.Equal(buf[:n], body[off:off+int64(n)]) || n != min(len(buf), len(body)-int(off)) {
					t.Errorf("read at %d: %d bytes, %v", off, n, err)
					return
				}
			}
		})
	}
	wg.Wait()
}

func TestReadGoesOnAfterABrokenTransfer(t *testing.T) {
	g := &bucketmounttest.Gateway{}
	body := random(3 << 20)
	g.Put("k", body)
	var broken atomic.Int32
	g.Before = func(w http.ResponseWriter, r *http.Request) bool {
		if !strings.Contains(r.URL.Path, "object") {
			return false
		}
		switch broken.Add(1) {
		case 1:
			w.WriteHeader(http.StatusServiceUnavailable)
			return true
		case 2: // half an answer, then the connection resets, as at a resume
			w.Header().Set("Content-Length", fmt.Sprint(len(body)))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(body[:1<<20])
			panic(http.ErrAbortHandler)
		}
		return false
	}
	client := newClient(t, g)
	var got bytes.Buffer
	if err := client.ReadRange(t.Context(), "k", lookup(t, client, "k").ETag, 0, int64(len(body)), &got); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.Bytes(), body) {
		t.Fatal("the read differs after a broken transfer")
	}
	last := g.Requests()
	if want := "object k bytes=0-"; strings.HasPrefix(last[len(last)-1], want) {
		t.Errorf("the last request started over: %q", last)
	}
}

func TestReaderNeverMixesVersions(t *testing.T) {
	g := &bucketmounttest.Gateway{}
	g.Put("k", bytes.Repeat([]byte("a"), 30<<20))
	client := newClient(t, g)
	object := lookup(t, client, "k")
	r := bucketmount.NewReader(client, bucketmount.NewMemory(), object)
	defer r.Close()
	if err := r.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	g.Put("k", bytes.Repeat([]byte("b"), 30<<20))
	if _, err := r.ReadAt(t.Context(), make([]byte, 4096), 25<<20); !errors.Is(err, bucketmount.ErrChanged) {
		t.Fatalf("read of a replaced object: %v", err)
	}
	again := bucketmount.NewReader(client, bucketmount.NewMemory(), object)
	defer again.Close()
	if err := again.Start(t.Context()); !errors.Is(err, bucketmount.ErrChanged) {
		t.Fatalf("open of a replaced object: %v", err)
	}
}

func TestErrorsNoRetryHelps(t *testing.T) {
	for status, want := range map[int]error{
		http.StatusForbidden: bucketmount.ErrDenied, bucketmount.StatusLimit: bucketmount.ErrLimit,
		http.StatusNotFound: bucketmount.ErrNotFound, http.StatusPreconditionFailed: bucketmount.ErrChanged,
	} {
		var asked atomic.Int32
		client := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			asked.Add(1)
			w.WriteHeader(status)
		}))
		if err := client.ReadRange(t.Context(), "k", "", 0, 1, io.Discard); !errors.Is(err, want) || asked.Load() != 1 {
			t.Errorf("status %d: %v after %d requests, want %v", status, err, asked.Load(), want)
		}
	}
}

func TestOpenFilesShareABoundedMemory(t *testing.T) {
	g := &bucketmounttest.Gateway{}
	body := random(8 << 20)
	const files = 100
	for i := range files {
		g.Put(fmt.Sprintf("%03d", i), body)
	}
	client := newClient(t, g)
	memory := bucketmount.NewMemory()
	var wg sync.WaitGroup
	for i := range files {
		r := bucketmount.NewReader(client, memory, lookup(t, client, fmt.Sprintf("%03d", i)))
		defer r.Close()
		wg.Go(func() {
			rnd := rand.New(rand.NewPCG(uint64(i), 1)) //nolint:gosec // G404: test offsets
			buf := make([]byte, 4096)
			for range 4 {
				off := rnd.Int64N(int64(len(body) - len(buf)))
				if n, err := r.ReadAt(t.Context(), buf, off); err != nil || !bytes.Equal(buf[:n], body[off:off+int64(n)]) {
					t.Errorf("read at %d: %d bytes, %v", off, n, err)
				}
				if held := memory.Held(); held > bucketmount.ReadMemory {
					t.Errorf("open files hold %d MiB", held>>20)
				}
			}
		})
	}
	wg.Wait()
}

func TestReadAfterStorageRecovered(t *testing.T) {
	g := &bucketmounttest.Gateway{}
	body := random(24 << 20)
	g.Put("k", body)
	client := newClient(t, g)
	client.SetRetry(50 * time.Millisecond)
	object := lookup(t, client, "k")
	var down atomic.Bool
	var refused atomic.Int32
	g.Before = func(w http.ResponseWriter, r *http.Request) bool {
		// The first block arrives; what is read ahead does not.
		if !down.Load() || strings.HasPrefix(r.Header.Get("Range"), "bytes=0-") {
			return false
		}
		refused.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
		return true
	}
	down.Store(true)
	r := bucketmount.NewReader(client, bucketmount.NewMemory(), object)
	defer r.Close()
	buf := make([]byte, 128<<10)
	for off := int64(0); off < 512<<10; off += int64(len(buf)) {
		if _, err := r.ReadAt(t.Context(), buf, off); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(500 * time.Millisecond) // the read-ahead gives up
	if refused.Load() == 0 {
		t.Fatal("nothing was read ahead")
	}
	down.Store(false)
	for off := int64(0); off < int64(len(body)); off += int64(len(buf)) {
		if n, err := r.ReadAt(t.Context(), buf, off); err != nil || !bytes.Equal(buf[:n], body[off:off+int64(n)]) {
			t.Fatalf("read at %d after storage recovered: %v", off, err)
		}
	}
}

func TestASlowTransferThatBreaksGoesOn(t *testing.T) {
	g := &bucketmounttest.Gateway{}
	body := random(4 << 20)
	g.Put("k", body)
	client := newClient(t, g)
	client.SetRetry(150 * time.Millisecond)
	etag := lookup(t, client, "k").ETag
	var asked atomic.Int32
	g.Before = func(w http.ResponseWriter, r *http.Request) bool {
		n := int(asked.Add(1))
		if n > 3 {
			return false
		}
		// Each attempt outlasts the retry time, brings 1 MiB and breaks.
		w.Header().Set("Content-Length", fmt.Sprint(len(body)))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(body[(n-1)<<20 : n<<20])
		_ = http.NewResponseController(w).Flush()
		time.Sleep(200 * time.Millisecond)
		panic(http.ErrAbortHandler)
	}
	var got bytes.Buffer
	if err := client.ReadRange(t.Context(), "k", etag, 0, int64(len(body)), &got); err != nil || !bytes.Equal(got.Bytes(), body) {
		t.Fatalf("read %d bytes: %v", got.Len(), err)
	}
	// Without progress it still ends.
	g.Before = func(w http.ResponseWriter, _ *http.Request) bool {
		w.WriteHeader(http.StatusServiceUnavailable)
		return true
	}
	if err := client.ReadRange(t.Context(), "k", etag, 0, 1, io.Discard); err == nil {
		t.Fatal("a read of storage that is down ended without an error")
	}
}

func TestADirectoryPagesAfterItsObject(t *testing.T) {
	g := &bucketmounttest.Gateway{}
	g.Put("aaa", []byte("x"))
	g.Put("data", []byte("x"))
	for i := range 1200 {
		g.Put(fmt.Sprintf("data-%04d", i), []byte("x"))
	}
	g.Put("data/x.csv", []byte("x"))
	tree := bucketmount.NewTree(newClient(t, g))
	// Another name fills the cache with the first page, which has only "data".
	if _, err := tree.Lookup(t.Context(), "", "aaa"); err != nil {
		t.Fatal(err)
	}
	g.Requests()
	if e, err := tree.Lookup(t.Context(), "", "aaa"); err != nil || e.Dir || len(g.Requests()) != 0 {
		t.Errorf("a name the page settles was asked for again: %+v, %v", e, err)
	}
	if e, err := tree.Lookup(t.Context(), "", "data"); err != nil || !e.Dir {
		t.Errorf("lookup: %+v, %v, want a directory", e, err)
	}
	if _, err := tree.Lookup(t.Context(), "data/", "x.csv"); err != nil {
		t.Errorf("a file below it: %v", err)
	}
	got := names(t, bucketmount.NewTree(newClient(t, g)), "")
	if len(got) != 1202 || !slices.Contains(got, "data/") || slices.Contains(got, "data") {
		t.Errorf("listed %d names; data/ %v, data %v", len(got), slices.Contains(got, "data/"), slices.Contains(got, "data"))
	}
}

func TestLookingAtAFileReadsNothingAhead(t *testing.T) {
	g := &bucketmounttest.Gateway{}
	body := random(30 << 20)
	g.Put("k", body)
	client := newClient(t, g)
	r := bucketmount.NewReader(client, bucketmount.NewMemory(), lookup(t, client, "k"))
	defer r.Close()
	g.Requests()
	if err := r.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4096)
	for _, off := range []int64{0, int64(len(body) - len(buf)), 15 << 20, 15<<20 + 4096} {
		if n, err := r.ReadAt(t.Context(), buf, off); err != nil || !bytes.Equal(buf[:n], body[off:off+int64(n)]) {
			t.Fatalf("read at %d: %v", off, err)
		}
	}
	time.Sleep(100 * time.Millisecond)
	if got := g.Requests(); len(got) != 3 {
		t.Errorf("a header, a footer and a page made %d requests: %q", len(got), got)
	}
}

// A program repeats a call that was interrupted, so a stall must not look like
// one.
func TestAStalledAnswerIsNotAnInterrupt(t *testing.T) {
	client := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") != "" {
			w.WriteHeader(http.StatusPartialContent)
		}
		_ = http.NewResponseController(w).Flush()
		<-r.Context().Done()
	}))
	client.SetStall(30 * time.Millisecond)
	client.SetRetry(100 * time.Millisecond)
	if err := client.ReadRange(t.Context(), "k", "", 0, 10, io.Discard); err == nil || errors.Is(err, context.Canceled) {
		t.Errorf("a stalled read: %v", err)
	}
	if _, err := client.List(t.Context(), "", true, "", 10); err == nil || errors.Is(err, context.Canceled) {
		t.Errorf("a stalled listing: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(10*time.Millisecond, cancel)
	if err := client.ReadRange(ctx, "k", "", 0, 10, io.Discard); !errors.Is(err, context.Canceled) {
		t.Errorf("an interrupted read: %v", err)
	}
}

func TestAListingGoesBack(t *testing.T) {
	for _, count := range []int{10, 2500} {
		g := &bucketmounttest.Gateway{}
		for i := range count {
			g.Put(fmt.Sprintf("d/%04d", i), []byte("x"))
		}
		tree := bucketmount.NewTree(newClient(t, g))
		for _, from := range []string{"storage", "memory"} {
			l := tree.List("d/")
			read := func() (out []string) {
				for {
					e, ok, err := l.Next(t.Context())
					if err != nil {
						t.Fatal(err)
					}
					if !ok {
						return out
					}
					out = append(out, e.Name)
				}
			}
			first := read()
			if err := l.Seek(t.Context(), uint64(count-3)); err != nil { //nolint:gosec // G115: positive
				t.Fatal(err)
			}
			if got := read(); !slices.Equal(got, first[count-3:]) {
				t.Errorf("%d names from %s: the last three are %q, were %q", count, from, got, first[count-3:])
			}
			if err := l.Seek(t.Context(), 0); err != nil {
				t.Fatal(err)
			}
			if got := read(); len(got) != count {
				t.Errorf("%d names from %s: %d after going back", count, from, len(got))
			}
		}
	}
}

func TestNamesThatCannotBeKeysAreMissing(t *testing.T) {
	g := &bucketmounttest.Gateway{}
	deep := strings.Repeat(strings.Repeat("d", 249)+"/", 4)
	for i := range 1100 {
		g.Put(fmt.Sprintf("%s%04d", deep, i), []byte("x"))
	}
	// The mount's prefix takes 20 bytes more, and the gateway says so.
	g.Before = func(w http.ResponseWriter, r *http.Request) bool {
		if len(r.URL.Query().Get("prefix")) <= 1004 {
			return false
		}
		w.WriteHeader(http.StatusNotFound)
		return true
	}
	tree := bucketmount.NewTree(newClient(t, g))
	if _, err := tree.Lookup(t.Context(), deep, "0000"); err != nil {
		t.Fatal(err)
	}
	g.Requests()
	for _, name := range []string{"caf\xe9", strings.Repeat("x", 30)} {
		if _, err := tree.Lookup(t.Context(), deep, name); !errors.Is(err, bucketmount.ErrNotFound) || len(g.Requests()) != 0 {
			t.Errorf("%q: %v", name, err)
		}
	}
	if _, err := tree.Lookup(t.Context(), deep, strings.Repeat("x", 10)); !errors.Is(err, bucketmount.ErrNotFound) {
		t.Errorf("a name the gateway cannot ask for: %v", err)
	}
}
