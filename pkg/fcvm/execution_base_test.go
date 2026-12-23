package fcvm

// adr: 171 — amendment 7.

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/wire"
)

const testExecutionBaseKey = "base/runner-node24-amd64.ext4"

func newExecutionBaseManager(ctx context.Context, t *testing.T, base, sidecar string) *Manager {
	t.Helper()
	backend, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	put := func(key, body string) {
		if err := backend.Put(ctx, key, bytes.NewReader([]byte(body))); err != nil {
			t.Fatal(err)
		}
	}
	put(testExecutionBaseKey, base)
	put(wire.ScanKeyForBaseKey(testExecutionBaseKey), `{"image":"test","findings":{"CRITICAL":0}}`)
	if sidecar != "" {
		put(testExecutionBaseKey+".digest", sidecar)
	}
	m := NewManager(&fakeRunner{}, &fakeVMM{}, Paths{}, testFCVersion, nil, nil)
	m.WithStorage(backend)
	return m
}

func TestExecutionBaseIdentityNamesTheBaseThisNodeBoots(t *testing.T) {
	ctx := context.Background()
	guest := strings.Repeat("ab", 32)
	sidecar := "sha256:" + strings.Repeat("cd", 32) + "\nfaas-base-layout-v3\nguest-init-sha256=" + guest + "\nsource-ref=ghcr.io/x/runner-node24@sha256:" + strings.Repeat("ef", 32) + "\n"
	m := newExecutionBaseManager(ctx, t, "node24-base-built-by-this-release", sidecar)
	base, gotGuest, err := m.ExecutionBaseIdentity(ctx, testExecutionBaseKey)
	if err != nil {
		t.Fatal(err)
	}
	if want := strings.TrimPrefix(sha256Of("node24-base-built-by-this-release"), "sha256:"); base != want {
		t.Fatalf("base digest = %s, want the content digest of the attached file %s", base, want)
	}
	if gotGuest != guest {
		t.Fatalf("guest-init digest = %s, want %s", gotGuest, guest)
	}
}

func TestExecutionBaseIdentityRefusesWhatItCannotName(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name, key, sidecar string
	}{
		{"no digest sidecar", testExecutionBaseKey, ""},
		{"sidecar without guest-init", testExecutionBaseKey, "sha256:" + strings.Repeat("cd", 32) + "\nfaas-base-layout-v3\n"},
		{"malformed guest-init", testExecutionBaseKey, "guest-init-sha256=nothex\n"},
		{"not a base key", "../etc/passwd", "guest-init-sha256=" + strings.Repeat("ab", 32) + "\n"},
		{"base not stored", "base/runner-python313-amd64.ext4", "guest-init-sha256=" + strings.Repeat("ab", 32) + "\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newExecutionBaseManager(ctx, t, "base", tc.sidecar)
			if _, _, err := m.ExecutionBaseIdentity(ctx, tc.key); !errors.Is(err, ErrExecutionBaseUnidentified) {
				t.Fatalf("err = %v, want ErrExecutionBaseUnidentified", err)
			}
		})
	}
}

func TestExecutionBaseIdentityNeedsStorage(t *testing.T) {
	m := NewManager(&fakeRunner{}, &fakeVMM{}, Paths{}, testFCVersion, nil, nil)
	if _, _, err := m.ExecutionBaseIdentity(context.Background(), testExecutionBaseKey); !errors.Is(err, ErrExecutionNotConfigured) {
		t.Fatalf("err = %v, want ErrExecutionNotConfigured", err)
	}
}
