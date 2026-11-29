package migrations_test

import (
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/migrations"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
)

func TestObjectMultipartURLChecksumMigration(t *testing.T) {
	pool := pgtest.OpenMigrated(t)
	if err := db.MigrateUp(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
	data, err := migrations.FS.ReadFile("20261129154043200_object_multipart_url_checksum.sql")
	if err != nil {
		t.Fatal(err)
	}
	up, down, ok := strings.Cut(string(data), "-- +goose Down")
	if !ok {
		t.Fatal("missing migration rollback")
	}
	const checksum = `,"checksum_sha256":"ungWv48Bz+pBQUDeXa4iI7ADYaOWF3qctBD/YfIAFa0="`
	part := `{"method":"PUT","key":"key","size_bytes":3,"expires_in":60,"content_type":"application/octet-stream","multipart":{"upload_id":"` + uuid.NewString() + `","part_number":1`
	check := func(request string, want bool) {
		t.Helper()
		var got bool
		if err := pool.QueryRow(t.Context(), `SELECT valid_object_conditional_url_request($1::jsonb)`, request).Scan(&got); err != nil || got != want {
			t.Fatalf("validator for %s = %v, %v, want %v", request, got, err, want)
		}
	}
	if _, err = pool.Exec(t.Context(), down); err != nil {
		t.Fatal(err)
	}
	check(part+`}}`, true)
	check(part+checksum+`}}`, false)
	for range 2 {
		if _, err = pool.Exec(t.Context(), up); err != nil {
			t.Fatal(err)
		}
	}
	check(part+checksum+`}}`, true)
	check(part+`}}`, true)
	check(part+`,"checksum_sha256":null}}`, false)
	check(part+`,"checksum_sha256":"bad"}}`, false)
	check(part+checksum+`},"if_none_match":"*"}`, false)
	check(`{"method":"PUT","key":"key","size_bytes":3,"expires_in":60,"if_none_match":"*"}`, true)
}
