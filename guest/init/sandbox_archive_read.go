package main

// adr: 20261218142233, as built slice 2 (files) — an archive reads its
// small files ahead, several at a time, and writes them in walk order. One
// at a time, each waits for its own disk read: 4 KiB files archived at
// 7 MiB/s while the gzip could take four times that.

import (
	"archive/tar"
	"errors"
	"io"
	"io/fs"
	"os"
	"strings"
	"sync"
)

const (
	// archiveReaders is how many entries are read at once.
	archiveReaders = 8
	// archiveReadAhead bounds the entries read but not yet written, so with
	// archiveSmallFile the memory they hold: 2 MiB.
	archiveReadAhead = 32
	// archiveSmallFile is the largest file read ahead; a larger one is
	// streamed, where the kernel's own read-ahead works.
	archiveSmallFile = 64 << 10
)

var errArchiveStopped = errors.New("archive stopped")

// archiveEntry is one entry on its way from the walk to the archive.
type archiveEntry struct {
	name  string
	entry fs.DirEntry
	// hdr is nil for a special file, which an archive leaves out. body holds
	// a small file; stream marks one the writer copies itself.
	hdr    *tar.Header
	body   []byte
	stream bool
	err    error
	// read closes once the fields above are set.
	read chan struct{}
}

// readArchiveEntries walks base inside root and calls write for each entry
// skip keeps, in walk order. It returns the first error in that order, after
// every reader stopped using root.
func readArchiveEntries(root *os.Root, base string, skip func(string, fs.DirEntry) (skip, skipDir bool),
	write func(*archiveEntry) error) error {
	ordered := make(chan *archiveEntry, archiveReadAhead)
	work := make(chan *archiveEntry)
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for range archiveReaders {
		wg.Go(func() {
			for e := range work {
				e.load(root, base)
				close(e.read)
			}
		})
	}
	wg.Go(func() {
		defer close(ordered)
		defer close(work)
		send := func(e *archiveEntry) error {
			select {
			case ordered <- e:
				return nil
			case <-stop:
				return errArchiveStopped
			}
		}
		err := fs.WalkDir(root.FS(), base, func(name string, entry fs.DirEntry, err error) error {
			if err != nil || name == base {
				return err
			}
			if skipped, dir := skip(name, entry); dir {
				return fs.SkipDir
			} else if skipped {
				return nil
			}
			e := &archiveEntry{name: name, entry: entry, read: make(chan struct{})}
			if err := send(e); err != nil {
				return err
			}
			work <- e
			return nil
		})
		if err != nil && !errors.Is(err, errArchiveStopped) {
			failed := &archiveEntry{err: err, read: make(chan struct{})}
			close(failed.read)
			_ = send(failed)
		}
	})
	err := writeArchiveEntries(ordered, write)
	close(stop)
	for range ordered { // let the walk finish
	}
	wg.Wait()
	return err
}

func writeArchiveEntries(ordered <-chan *archiveEntry, write func(*archiveEntry) error) error {
	for e := range ordered {
		<-e.read
		if e.err != nil {
			return e.err
		}
		if e.hdr == nil {
			continue
		}
		if err := write(e); err != nil {
			return err
		}
	}
	return nil
}

// load reads what the archive stores of the entry, named relative to base.
func (e *archiveEntry) load(root *os.Root, base string) {
	info, err := e.entry.Info()
	if err != nil {
		e.err = err
		return
	}
	link := ""
	switch {
	case info.Mode()&fs.ModeSymlink != 0:
		if link, e.err = root.Readlink(e.name); e.err != nil {
			return
		}
	case !info.IsDir() && !info.Mode().IsRegular():
		return
	}
	hdr, err := tar.FileInfoHeader(info, link)
	if err != nil {
		e.err = err
		return
	}
	hdr.Name = e.name
	if base != "." {
		hdr.Name = strings.TrimPrefix(strings.TrimPrefix(e.name, base), "/")
	}
	if info.IsDir() {
		hdr.Name += "/"
	}
	hdr.Uname, hdr.Gname, hdr.Uid, hdr.Gid = "", "", 0, 0
	if info.Mode().IsRegular() {
		if e.stream = hdr.Size > archiveSmallFile; !e.stream {
			e.body, e.err = readArchiveFile(root, e.name, hdr.Size)
		}
	}
	e.hdr = hdr
}

// readArchiveFile reads the size bytes the file had when it was listed; one
// that shrank since fails, as a streamed one does.
func readArchiveFile(root *os.Root, name string, size int64) ([]byte, error) {
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	body := make([]byte, size)
	_, err = io.ReadFull(f, body)
	return body, err
}

// write adds the entry to tw and returns its file bytes.
func (e *archiveEntry) write(root *os.Root, tw *tar.Writer) (int64, error) {
	if err := tw.WriteHeader(e.hdr); err != nil {
		return 0, err
	}
	if !e.stream {
		n, err := tw.Write(e.body)
		return int64(n), err
	}
	f, err := root.Open(e.name)
	if err != nil {
		return 0, err
	}
	defer func() { _ = f.Close() }()
	return io.CopyN(tw, f, e.hdr.Size)
}
