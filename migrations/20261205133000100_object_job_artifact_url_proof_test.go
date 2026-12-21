package migrations_test

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
)

func TestObjectJobArtifactURLProofMigration(t *testing.T) {
	pool := pgtest.OpenMigrated(t)
	if err := db.MigrateUp(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
	const get = `{"method":"GET","key":"job","expires_in":60`
	const part = `,"version_id":"c7956389-7e8b-4718-bba3-cdc03ced935d","part_number":1,"download_part":{"offset":0,"size_bytes":3,"object_size_bytes":3,"parts_count":1}`
	digest := strings.Repeat("a", 64)
	proof := func(size, sha string) string {
		return `,"job_artifact":{"size_bytes":` + size + `,"sha256":"` + sha + `"}`
	}
	for _, tc := range []struct {
		name, payload string
		want          bool
	}{
		{"ordinary GET", get + "}", true},
		{"empty artifact", get + proof("0", digest) + "}", true},
		{"maximum artifact", get + proof("67108864", digest) + "}", true},
		{"versioned part", get + part + "}", true},
		{"artifact proof on a part", get + part + proof("3", digest) + "}", false},
		{"oversize artifact", get + proof("67108865", digest) + "}", false},
		{"fractional size", get + proof("1.5", digest) + "}", false},
		{"null size", get + proof("null", digest) + "}", false},
		{"wrong digest", get + proof("3", strings.ToUpper(digest)) + "}", false},
		{"null proof", get + `,"job_artifact":null}`, false},
		{"extra proof field", get + strings.TrimSuffix(proof("3", digest), "}") + `,"extra":true}}`, false},
		{"extra request field", get + proof("3", digest) + `,"extra":true}`, false},
		{"HEAD", strings.Replace(get, `"GET"`, `"HEAD"`, 1) + proof("3", digest) + "}", false},
		{"checksum mode", get + proof("3", digest) + `,"checksum_mode":"ENABLED"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got bool
			err := pool.QueryRow(t.Context(), `SELECT valid_object_conditional_url_request($1::jsonb)`, tc.payload).Scan(&got)
			if err != nil || got != tc.want {
				t.Fatalf("validator = %v, %v; want %v", got, err, tc.want)
			}
		})
	}
}
