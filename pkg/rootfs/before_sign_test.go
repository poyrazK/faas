package rootfs

// adr: 20261109170000 — signd signs a storage key once, so whatever can still
// ask for another build of a layer is settled before its signature.

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/storage"
)

func TestBeforeSignRunsBetweenPublishAndSignature(t *testing.T) {
	ctx := context.Background()
	guest := filepath.Join(t.TempDir(), "init")
	if err := os.WriteFile(guest, []byte("guest"), 0o755); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), "src.ext4")
	if err := os.WriteFile(src, []byte("recorded layer"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	recorded, err := ReadArtifactIdentity(ctx, f)
	_ = f.Close()
	if err != nil {
		t.Fatal(err)
	}
	const key = "apps/a/dep.ext4"
	paths := map[string]func(b *Builder, be storage.StorageBackend, before func(context.Context) error) error{
		"build": func(b *Builder, be storage.StorageBackend, before func(context.Context) error) error {
			_, err := b.Build(ctx, BuildInput{Manifest: api.AppManifest{Entrypoint: []string{"/app/handler"}},
				GuestInitPath: guest, Plan: api.PlanFree, Storage: be, StorageKey: key, BeforeSign: before})
			return err
		},
		"republish": func(b *Builder, be storage.StorageBackend, before func(context.Context) error) error {
			_, err := b.Republish(ctx, be, key, PublishedLayer{Path: src, Digest: recorded.Digest, Bytes: recorded.Bytes, BeforeSign: before})
			return err
		},
	}
	stale := errors.New("another node changed the base")
	for name, publish := range paths {
		for _, held := range []error{nil, stale} {
			t.Run(name, func(t *testing.T) {
				be, err := storage.NewLocalStorageBackend(t.TempDir())
				if err != nil {
					t.Fatal(err)
				}
				signer := &digestRecordingSigner{}
				calls := 0
				err = publish(NewBuilder(&appMkfsRetryRunner{}).WithSigner(signer), be, func(ctx context.Context) error {
					calls++
					rc, getErr := be.Get(ctx, key)
					if getErr != nil {
						t.Fatalf("BeforeSign ran before the layer was published: %v", getErr)
					}
					_ = rc.Close()
					if signer.digests+signer.signs != 0 {
						t.Fatal("BeforeSign ran after the signature")
					}
					return held
				})
				if calls != 1 {
					t.Fatalf("BeforeSign ran %d times, want once", calls)
				}
				if held == nil {
					if err != nil || signer.digests != 1 {
						t.Fatalf("err=%v signatures=%d, want one signature", err, signer.digests)
					}
					return
				}
				if !errors.Is(err, ErrHeldBeforeSign) || !errors.Is(err, stale) {
					t.Fatalf("err = %v, want ErrHeldBeforeSign wrapping the cause", err)
				}
				if signer.digests+signer.signs != 0 {
					t.Fatal("signed a layer BeforeSign held back")
				}
			})
		}
	}
}

// The full-rootfs path has no such step, so asking for one must not be
// ignored.
func TestFullRootfsRefusesBeforeSign(t *testing.T) {
	_, err := NewBuilder(nil).Build(context.Background(), BuildInput{FullRootfs: true, BeforeSign: func(context.Context) error { return nil }})
	if err == nil {
		t.Fatal("full-rootfs build ignored BeforeSign")
	}
}
