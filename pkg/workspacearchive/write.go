package workspacearchive

import (
	"archive/tar"
	"compress/gzip"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
)

// File is a regular file for WriteFiles. Name is its slash-separated path in
// the workspace.
type File struct {
	Name string
	Size int64
	Open func() (io.ReadCloser, error)
}

// WriteFiles writes files as a workspace archive. The same files give the same
// bytes whatever their order and times, so an upload of them can be reused.
func WriteFiles(w io.Writer, files []File) error {
	files = slices.SortedFunc(slices.Values(files), func(a, b File) int { return strings.Compare(a.Name, b.Name) })
	gz := gzip.NewWriter(w)
	tw := tar.NewWriter(gz)
	for _, f := range files {
		if err := writeFile(tw, f); err != nil {
			return fmt.Errorf("archive %s: %w", f.Name, err)
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return gz.Close()
}

func writeFile(tw *tar.Writer, f File) error {
	body, err := f.Open()
	if err != nil {
		return err
	}
	defer func() { _ = body.Close() }()
	if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: f.Name, Size: f.Size, Mode: 0o644, ModTime: time.Unix(0, 0)}); err != nil {
		return err
	}
	// A file that shrank or grew since it was measured is an error, not a
	// broken archive.
	if n, err := io.Copy(tw, io.LimitReader(body, f.Size)); err != nil || n != f.Size {
		if err == nil {
			err = io.ErrUnexpectedEOF
		}
		return err
	}
	if n, err := body.Read(make([]byte, 1)); n > 0 || (err != nil && err != io.EOF) { //nolint:errorlint // io.Reader returns io.EOF itself
		return fmt.Errorf("the file changed while it was read")
	}
	return nil
}
