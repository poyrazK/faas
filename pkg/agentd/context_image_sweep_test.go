package agentd_test

// adr: 20261117190000

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/agentd"
	"github.com/onebox-faas/faas/pkg/storage"
)

type fakeImageSweeper struct {
	keys    []string
	retired int
	kept    []string
}

func (f *fakeImageSweeper) RetireVersions(context.Context, int) (int64, error) {
	f.retired++
	return 0, nil
}

func (f *fakeImageSweeper) SweepImages(ctx context.Context, _ int, del func(context.Context, string) error) (int, error) {
	n := 0
	for _, key := range f.keys {
		if err := del(ctx, key); err != nil {
			f.kept = append(f.kept, key)
			return n, err
		}
		n++
	}
	return n, nil
}

// The control plane deletes context images itself; one already gone counts
// as deleted, and one that cannot be deleted keeps its row.
func TestContextBuildsSweepsImages(t *testing.T) {
	ctx := t.Context()
	store, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const key = "agent-contexts/a/images/src/x.ext4"
	if err := store.Put(ctx, key, strings.NewReader("image")); err != nil {
		t.Fatal(err)
	}
	images := &fakeImageSweeper{keys: []string{key, "agent-contexts/a/images/src/gone.ext4"}}
	b := &agentd.ContextBuilds{Images: images, Archives: &agentd.ContextArchives{Storage: store}, Log: slog.New(slog.DiscardHandler)}
	if err := b.SweepImages(ctx); err != nil || images.retired != 1 || len(images.kept) != 0 {
		t.Fatalf("sweep = %v, retired %d, kept %v", err, images.retired, images.kept)
	}
	if _, err := store.Get(ctx, key); !storage.IsNotFound(err) {
		t.Fatalf("the image is still stored: %v", err)
	}
	b.Archives.Storage = undeletable{store}
	if err := b.SweepImages(ctx); err == nil || len(images.kept) != 1 {
		t.Fatalf("a failed delete = %v, kept %v", err, images.kept)
	}
}

type undeletable struct{ storage.StorageBackend }

func (undeletable) Delete(context.Context, string) error { return errors.New("store down") }
