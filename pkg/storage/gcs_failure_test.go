package storage

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/iotest"
	"time"

	gcs "cloud.google.com/go/storage"
	"google.golang.org/api/option"
)

// The plain GCS client reports a network failure without a googleapi.Error;
// it is the store's all the same. A source that cannot be read is not.
func TestGCSFailuresAreBackendErrors(t *testing.T) {
	gone := httptest.NewServer(http.NotFoundHandler())
	endpoint := gone.URL
	gone.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	client, err := gcs.NewClient(context.Background(), option.WithEndpoint(endpoint), option.WithoutAuthentication(), gcs.WithJSONReads())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	backend, err := newGCSStorageBackend("faas-test-bucket", "", &googleGCSArtifactStore{client: client})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := backend.Get(ctx, "layers/a"); err == nil || !IsBackendError(err) {
		t.Fatalf("get: %v is not a store failure", err)
	}
	if _, err := copyContext(context.Background(), storeWriter{failingWriter{}}, iotest.OneByteReader(http.NoBody)); err != nil {
		t.Fatalf("empty copy: %v", err)
	}
	broken := errors.New("read tcp 10.0.0.1: reset")
	if _, err := io.WriteString(storeWriter{failingWriter{}}, "x"); !IsBackendError(err) {
		t.Fatalf("write: %v is not a store failure", err)
	}
	if _, err := copyContext(context.Background(), storeWriter{io.Discard}, iotest.ErrReader(broken)); !errors.Is(err, broken) || IsBackendError(err) {
		t.Fatalf("source: %v counts as the store's", err)
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("upload reset") }
