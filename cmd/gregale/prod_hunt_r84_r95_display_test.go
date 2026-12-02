package main_test

import (
	"path/filepath"
	"testing"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// Prod hunt r84: the `app cp` exec fallback redirected into a directory.
func TestAppCopyFallbackDestNamesFileInDirectory(t *testing.T) {
	dir := t.TempDir()
	if got, want := main.AppCopyFallbackDest(dir, "/app/data/report.csv"), filepath.Join(dir, "report.csv"); got != want {
		t.Fatalf("directory destination = %q, want %q", got, want)
	}
	if got, want := main.AppCopyFallbackDest("out/", "/app/x.log"), filepath.Join("out", "x.log"); got != want {
		t.Fatalf("trailing-slash destination = %q, want %q", got, want)
	}
	file := filepath.Join(dir, "copy.csv")
	if got := main.AppCopyFallbackDest(file, "/app/data/report.csv"); got != file {
		t.Fatalf("file destination = %q, want %q", got, file)
	}
}

// Prod hunt r95: a recoverable customer delete read as "deleting" for days.
func TestPostgresDisplayStateNamesRecoverableDelete(t *testing.T) {
	for _, tc := range []struct {
		db   api.ManagedPostgresDatabase
		want string
	}{
		{api.ManagedPostgresDatabase{State: "deleting", RestorableUntil: "2026-12-04T00:00:00Z"}, "deleted (recoverable)"},
		{api.ManagedPostgresDatabase{State: "deleting"}, "deleting"},
		{api.ManagedPostgresDatabase{State: "ready"}, "ready"},
	} {
		if got := main.PostgresDisplayState(tc.db); got != tc.want {
			t.Errorf("PostgresDisplayState(%+v) = %q, want %q", tc.db, got, tc.want)
		}
	}
}
