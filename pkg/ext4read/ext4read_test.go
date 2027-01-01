package ext4read_test

// adr: 20261228053000 §2 — a volume's files are listed and read from its
// stored image, never mounted: what e2fsprogs and the kernel write reads back
// the same, an image cloned from a running guest reads as its journal
// leaves it, and a hostile image is an error, not a crash or a long loop.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/ext4read"
)

type image struct{ *os.File }

func (i image) ReadAt(_ context.Context, p []byte, off int64) error {
	_, err := i.File.ReadAt(p, off)
	return err
}

type memory []byte

func (m memory) ReadAt(_ context.Context, p []byte, off int64) error {
	if off < 0 || off > int64(len(m)) || int64(len(p)) > int64(len(m))-off {
		return io.ErrUnexpectedEOF
	}
	copy(p, m[off:])
	return nil
}

func tool(t testing.TB, name string) string {
	t.Helper()
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	for _, dir := range []string{"/usr/sbin", "/sbin", "/opt/homebrew/opt/e2fsprogs/sbin", "/usr/local/opt/e2fsprogs/sbin"} {
		if p := filepath.Join(dir, name); func() bool { _, err := os.Stat(p); return err == nil }() {
			return p
		}
	}
	t.Skipf("%s is not installed", name)
	return ""
}

func run(t testing.TB, stdin, name string, args ...string) string {
	t.Helper()
	cmd := exec.Command(tool(t, name), args...)
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if err != nil && (name != "e2fsck" || !errors.As(err, &exit) || exit.ExitCode() != 1) {
		t.Fatalf("%s %v: %v\n%s", name, args, err, out)
	}
	return string(out)
}

func write(t testing.TB, p string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0o640); err != nil {
		t.Fatal(err)
	}
}

func pattern(n int, seed uint64) []byte {
	r := rand.New(rand.NewPCG(seed, 1))
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(r.Uint32())
	}
	return b
}

// tree fills dir with what a session leaves on a volume.
func tree(t testing.TB, dir string) map[string][]byte {
	t.Helper()
	files := map[string][]byte{
		"empty": nil, "hello.txt": []byte("hello\n"), "deep/er/and deeper/ü.bin": pattern(3*4096+17, 1), "big.bin": pattern(5<<20+123, 2),
	}
	// Enough names for an indexed directory.
	for i := range 1500 {
		files[fmt.Sprintf("many/file-with-a-longish-name-%05d", i)] = []byte{byte(i)}
	}
	for p, data := range files {
		write(t, filepath.Join(dir, p), data)
	}
	// More extents than fit one node: data and holes in turn.
	sparse := filepath.Join(dir, "sparse")
	f, err := os.Create(sparse)
	if err != nil {
		t.Fatal(err)
	}
	const pieces = 1000
	want := make([]byte, pieces*2*4096+4096)
	for i := range pieces {
		piece := pattern(4096, uint64(i))
		copy(want[i*2*4096:], piece)
		if _, err := f.WriteAt(piece, int64(i)*2*4096); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(f.Truncate(int64(len(want))), f.Close()); err != nil {
		t.Fatal(err)
	}
	files["sparse"] = want
	for link, target := range map[string]string{"short": "hello.txt", "long": strings.Repeat("a/", 60) + "end"} {
		if err := os.Symlink(target, filepath.Join(dir, link)); err != nil {
			t.Fatal(err)
		}
	}
	return files
}

func mkfs(t testing.TB, dir, size string, args ...string) string {
	t.Helper()
	img := filepath.Join(t.TempDir(), "v.ext4")
	args = append(args, "-q", "-F", "-t", "ext4", "-m", "0", "-L", "gregale-sbx", "-E", "lazy_itable_init=1,lazy_journal_init=1,root_owner=1000:1000")
	if dir != "" {
		args = append(args, "-d", dir)
	}
	run(t, "", "mke2fs", append(args, img, size)...)
	return img
}

func open(t testing.TB, img string) *ext4read.FS {
	t.Helper()
	f, err := os.Open(img) //nolint:forbidigo // test-owned image.
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	fs, err := ext4read.Open(context.Background(), image{f})
	if err != nil {
		t.Fatal(err)
	}
	return fs
}

func content(fs *ext4read.FS, p string) ([]byte, error) {
	ctx := context.Background()
	f, err := fs.OpenFile(ctx, p)
	if err != nil {
		return nil, err
	}
	// Odd reads, across block and extent ends.
	var out []byte
	buf := make([]byte, 100_003)
	for {
		n, err := f.ReadAt(ctx, buf, int64(len(out)))
		out = append(out, buf[:n]...)
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
	}
}

func names(t testing.TB, fs *ext4read.FS, p string) []string {
	t.Helper()
	entries, _, err := fs.Entries(context.Background(), p, "", 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name)
	}
	slices.Sort(out)
	return out
}

func TestReadsWhatMke2fsWrote(t *testing.T) {
	src := t.TempDir()
	files := tree(t, src)
	for name, args := range map[string][]string{
		"defaults":      nil,
		"1 KB blocks":   {"-b", "1024"},
		"meta_bg":       {"-O", "meta_bg,^resize_inode"},
		"32-bit":        {"-O", "^64bit"},
		"no checksums":  {"-O", "^metadata_csum"},
		"small inodes":  {"-I", "128"},
		"without index": {"-O", "^dir_index"},
		"4 KB blocks":   {"-b", "4096"},
	} {
		t.Run(name, func(t *testing.T) {
			fs := open(t, mkfs(t, src, "300M", args...))
			for p, want := range files {
				got, err := content(fs, p)
				if err != nil || !bytes.Equal(got, want) {
					t.Fatalf("%s = %d bytes %v, want %d", p, len(got), err, len(want))
				}
			}
			if got := names(t, fs, "/"); !slices.Equal(got, []string{"big.bin", "deep", "empty", "hello.txt", "long", "lost+found", "many", "short", "sparse"}) {
				t.Fatalf("/ = %v", got)
			}
			if got := names(t, fs, "many/"); len(got) != 1500 || got[1499] != "file-with-a-longish-name-01499" {
				t.Fatalf("many = %d names", len(got))
			}
		})
	}
}

func TestStat(t *testing.T) {
	src := t.TempDir()
	tree(t, src)
	at := time.Date(2041, 5, 6, 7, 8, 9, 0, time.UTC) // past 2038: the extra epoch bits
	img := mkfs(t, src, "300M")
	run(t, "", "debugfs", "-w", "-R", fmt.Sprintf("sif hello.txt mtime @0x%x", at.Unix()), img)
	fs := open(t, img)
	ctx := context.Background()
	i, err := fs.Stat(ctx, "/hello.txt")
	if err != nil || i.Name != "hello.txt" || i.Type != "file" || i.Mode != 0o640 || i.Size != 6 || !i.ModTime.Equal(at) {
		t.Fatalf("stat = %+v %v", i, err)
	}
	if i, err = fs.Stat(ctx, "/"); err != nil || i.Type != "dir" || i.UID != 1000 || i.GID != 1000 {
		t.Fatalf("root = %+v %v", i, err)
	}
	for p, want := range map[string]string{"short": "hello.txt", "long": strings.Repeat("a/", 60) + "end"} {
		if i, err := fs.Stat(ctx, p); err != nil || i.Type != "symlink" || i.Target != want {
			t.Fatalf("%s = %+v %v", p, i, err)
		}
	}
	for p, want := range map[string]error{"nothing": ext4read.ErrNotFound, "deep/x": ext4read.ErrNotFound, "hello.txt/x": ext4read.ErrNotDirectory,
		"short/x": ext4read.ErrNotDirectory} {
		if _, err := fs.Stat(ctx, p); !errors.Is(err, want) {
			t.Fatalf("%s: %v, want %v", p, err, want)
		}
	}
	if _, err := fs.OpenFile(ctx, "short"); !errors.Is(err, ext4read.ErrNotRegular) {
		t.Fatalf("open a symlink: %v", err)
	}
	if _, err := fs.OpenFile(ctx, "../deep"); !errors.Is(err, ext4read.ErrNotRegular) {
		t.Fatalf("open a directory: %v", err)
	}
}

// dirty leaves in img's journal, committed and not written in place, the
// blocks that differ between img and a copy edited with debugfs.
func dirty(t testing.TB, img, edit string, revoke string) {
	t.Helper()
	before, err := os.ReadFile(img)
	if err != nil {
		t.Fatal(err)
	}
	edited := img + ".edited"
	if err := os.WriteFile(edited, before, 0o600); err != nil {
		t.Fatal(err)
	}
	run(t, edit, "debugfs", "-w", "-f", "-", edited)
	after, err := os.ReadFile(edited)
	if err != nil {
		t.Fatal(err)
	}
	const bs = 4096
	var blocks []string
	raw := img + ".blocks"
	var data []byte
	for i := 0; i < len(before); i += bs {
		if !bytes.Equal(before[i:i+bs], after[i:i+bs]) {
			blocks = append(blocks, fmt.Sprint(i/bs))
			data = append(data, after[i:i+bs]...)
		}
	}
	if len(blocks) < 4 {
		t.Fatalf("the edit changed %d blocks", len(blocks))
	}
	if err := os.WriteFile(raw, data, 0o600); err != nil {
		t.Fatal(err)
	}
	script := "jo -c\njw -b " + strings.Join(blocks, ",") + " " + raw + "\n"
	if revoke != "" {
		script += "jw -r " + revoke + "\n"
	}
	out := run(t, script+"jc\n", "debugfs", "-w", "-f", "-", img)
	if strings.Contains(out, "error") || strings.Contains(out, "sage") {
		t.Fatalf("debugfs journal write: %s", out)
	}
}

func TestReplaysTheJournal(t *testing.T) {
	src := t.TempDir()
	write(t, filepath.Join(src, "old"), []byte("old"))
	img := mkfs(t, src, "64M", "-b", "4096")
	added := filepath.Join(t.TempDir(), "added")
	want := pattern(200_000, 9)
	write(t, added, want)
	dirty(t, img, "mkdir new\nwrite "+added+" new/added\nrm old\n", "")

	fs := open(t, img)
	if got, err := content(fs, "new/added"); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("a file only in the journal = %d bytes %v", len(got), err)
	}
	if _, err := fs.Stat(context.Background(), "old"); !errors.Is(err, ext4read.ErrNotFound) {
		t.Fatalf("a file the journal removes: %v", err)
	}

	// e2fsck's replay agrees.
	run(t, "", "e2fsck", "-E", "journal_only", "-p", img)
	fs = open(t, img)
	if got, err := content(fs, "new/added"); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("after e2fsck = %d bytes %v", len(got), err)
	}
}

// A block freed and used again for a file's data must not get its old,
// journaled contents back.
func TestRevokedBlocksAreNotReplayed(t *testing.T) {
	src := t.TempDir()
	write(t, filepath.Join(src, "data"), bytes.Repeat([]byte("new!"), 4096))
	img := mkfs(t, src, "64M", "-b", "4096")
	first := strings.Fields(run(t, "", "debugfs", "-R", "blocks data", img))
	block := first[len(first)-1]
	stale := filepath.Join(t.TempDir(), "stale")
	write(t, stale, bytes.Repeat([]byte("old?"), 1024))
	run(t, "jo -c\njw -b "+block+" "+stale+"\njw -r "+block+"\njc\n", "debugfs", "-w", "-f", "-", img)
	got, err := content(open(t, img), "data")
	if err != nil || bytes.Contains(got, []byte("old?")) {
		t.Fatalf("a revoked block came back (%v)", err)
	}
	// Without the revoke it would have.
	img = mkfs(t, src, "64M", "-b", "4096")
	run(t, "jo -c\njw -b "+block+" "+stale+"\njc\n", "debugfs", "-w", "-f", "-", img)
	if got, err = content(open(t, img), "data"); err != nil || !bytes.Contains(got, []byte("old?")) {
		t.Fatalf("the journal was not replayed (%v)", err)
	}
}

// everything walks and reads an image, as far as it lets itself be read.
func everything(ctx context.Context, src ext4read.Source) error {
	fs, err := ext4read.Open(ctx, src)
	if err != nil {
		return err
	}
	var errs []error
	budget := 200
	var walk func(dir string, depth int)
	walk = func(dir string, depth int) {
		entries, _, err := fs.Entries(ctx, dir, "", 1000)
		errs = append(errs, err)
		for _, e := range entries {
			if budget--; budget < 0 || depth > 6 {
				return
			}
			i, err := fs.EntryInfo(ctx, e)
			if errs = append(errs, err); err != nil {
				continue
			}
			p := dir + "/" + e.Name
			switch i.Type {
			case "dir":
				walk(p, depth+1)
			case "file":
				f, err := fs.OpenFile(ctx, p)
				if errs = append(errs, err); err == nil {
					_, err = f.ReadAt(ctx, make([]byte, 64<<10), max(0, i.Size-64<<10))
					if !errors.Is(err, io.EOF) {
						errs = append(errs, err)
					}
				}
			}
		}
	}
	walk("", 0)
	return errors.Join(errs...)
}

func smallImage(t testing.TB) []byte {
	t.Helper()
	src := t.TempDir()
	write(t, filepath.Join(src, "dir/file"), pattern(20_000, 3))
	write(t, filepath.Join(src, "top"), []byte("top"))
	img := mkfs(t, src, "8M", "-b", "4096")
	added := filepath.Join(t.TempDir(), "added")
	write(t, added, []byte("added"))
	dirty(t, img, "write "+added+" added\n", "")
	b, err := os.ReadFile(img)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Any bytes a guest leaves are an error at worst.
func TestDamagedImagesAreErrors(t *testing.T) {
	good := smallImage(t)
	if err := everything(context.Background(), memory(good)); err != nil {
		t.Fatalf("the undamaged image: %v", err)
	}
	// Damage where metadata is: blocks that hold anything.
	var used []int
	for i := 0; i < len(good); i += 512 {
		if !bytes.Equal(good[i:i+512], make([]byte, 512)) {
			used = append(used, i)
		}
	}
	failed := 0
	r := rand.New(rand.NewPCG(7, 7))
	for round := range 4000 {
		img := slices.Clone(good)
		for range 1 + r.IntN(8) {
			at := used[r.IntN(len(used))] + r.IntN(512)
			if round%4 == 0 {
				at = 1024 + r.IntN(0x180) // the superblock
			}
			img[at] = []byte{0, 1, 0x7f, 0x80, 0xff, byte(r.Uint32())}[r.IntN(6)]
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		err := everything(ctx, memory(img))
		if ctx.Err() != nil {
			t.Fatalf("round %d took over 20 s: %x", round, sha256.Sum256(img))
		}
		cancel()
		if err != nil {
			failed++
		}
	}
	if failed == 0 {
		t.Fatal("no damage was noticed")
	}
}

func FuzzImage(f *testing.F) {
	good := smallImage(f)
	f.Add(uint32(1024), []byte{1})
	f.Fuzz(func(_ *testing.T, at uint32, patch []byte) {
		img := slices.Clone(good)
		copy(img[int(at)%len(img):], patch)
		_ = everything(context.Background(), memory(img))
	})
}

func TestNotAnImage(t *testing.T) {
	if _, err := ext4read.Open(context.Background(), memory(make([]byte, 1<<20))); !errors.Is(err, ext4read.ErrCorrupt) {
		t.Fatalf("zeros: %v", err)
	}
	if _, err := ext4read.Open(context.Background(), memory(nil)); err == nil {
		t.Fatal("an empty image opened")
	}
}

// A listing holds one page's names however many the directory has.
func TestEntriesPageByPage(t *testing.T) {
	src := t.TempDir()
	var want []string
	for i := range 500 {
		want = append(want, fmt.Sprintf("f%03d", i))
		write(t, filepath.Join(src, "d", want[i]), nil)
	}
	fs := open(t, mkfs(t, src, "64M", "-b", "4096"))
	var got []string
	for after, more := "", true; more; {
		var page []ext4read.Entry
		var err error
		page, more, err = fs.Entries(context.Background(), "d", after, 7)
		if err != nil || len(page) == 0 || len(page) > 7 || more != (len(page)+len(got) < len(want)) {
			t.Fatalf("after %q: %d names, more %v, %v", after, len(page), more, err)
		}
		for _, e := range page {
			got = append(got, e.Name)
		}
		after = got[len(got)-1]
	}
	if !slices.Equal(got, want) {
		t.Fatalf("pages = %v", got)
	}
}

// The guest chooses its journal's length, and what one describes is held in
// memory: past the longest mke2fs makes, only a clean one is accepted.
func TestLongJournal(t *testing.T) {
	src := t.TempDir()
	write(t, filepath.Join(src, "a"), []byte("a"))
	img := mkfs(t, src, "4G", "-b", "4096", "-J", "size=1100")
	if got, err := content(open(t, img), "a"); err != nil || string(got) != "a" {
		t.Fatalf("with a clean journal = %q, %v", got, err)
	}
	run(t, "jo\njw -b 900000 /dev/zero\njc\n", "debugfs", "-w", "-f", "-", img)
	f, err := os.Open(img) //nolint:forbidigo // test-owned image.
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if _, err := ext4read.Open(context.Background(), image{f}); !errors.Is(err, ext4read.ErrUnsupported) || !strings.Contains(err.Error(), "a journal of") {
		t.Fatalf("a journal of 1100 MiB to replay: %v", err)
	}
}
