package datamove

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
)

// Supabase Storage → Data API file storage (ADR-20261208120000 §3). The
// object list comes from the source database; each file's bytes come from
// Supabase's Storage API with the service-role key and go to the Data API's
// storage route with a server key acting as the file's owner, so owner
// policies keep matching. Nothing passes through Gregale's control plane.

// StorageObject is one Supabase file.
type StorageObject struct {
	Bucket, Name, Owner, ContentType string
	Size                             int64
}

// Path is bucket/name, as reports name a file.
func (o StorageObject) Path() string { return o.Bucket + "/" + o.Name }

// StorageInventory is what Supabase Storage holds.
type StorageInventory struct {
	Objects  []StorageObject
	Buckets  map[string]string // Supabase bucket id → Data API bucket name
	Problems []Problem
}

var dataAPIBucket = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)

// DataAPIBucket is the name a Supabase bucket goes by in Data API storage
// routes: lower case, other characters as _.
func DataAPIBucket(id string) (string, bool) {
	name := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '_':
			return r
		case r >= 'A' && r <= 'Z':
			return r + 'a' - 'A'
		}
		return '_'
	}, id)
	return name, dataAPIBucket.MatchString(name)
}

// InspectStorage lists Supabase buckets and objects and reports what does
// not carry over: storage policies are rewritten by hand on
// storage_objects, and a public bucket needs the public-read allowlist.
func InspectStorage(ctx context.Context, q pgx.Tx) (*StorageInventory, error) {
	inv := &StorageInventory{Buckets: map[string]string{}}
	var exists bool
	if err := q.QueryRow(ctx, `SELECT to_regclass('storage.objects') IS NOT NULL AND to_regclass('storage.buckets') IS NOT NULL`).Scan(&exists); err != nil {
		return nil, fmt.Errorf("look for Supabase Storage: %w", err)
	}
	if !exists {
		return nil, errors.New("the source has no Supabase Storage (storage.objects)")
	}
	rows, err := q.Query(ctx, `SELECT id, coalesce(public, false) FROM storage.buckets ORDER BY id COLLATE "C"`)
	if err != nil {
		return nil, fmt.Errorf("list buckets: %w", err)
	}
	var id string
	var public bool
	taken := map[string]string{}
	if _, err := pgx.ForEachRow(rows, []any{&id, &public}, func() error {
		name, ok := DataAPIBucket(id)
		switch {
		case !ok:
			inv.Problems = append(inv.Problems, Problem{Object: "bucket " + id, Reason: "has no Data API bucket name (it must start with a letter); rename it and copy its files by hand"})
		case taken[name] != "":
			// Its files would land on, and overwrite, the other bucket's.
			inv.Problems = append(inv.Problems, Problem{Object: "bucket " + id, Reason: "goes by " + name + " on the Data API, as bucket " + taken[name] + " does; its files were not copied"})
		default:
			taken[name] = id
			inv.Buckets[id] = name
			if public {
				inv.Problems = append(inv.Problems, Problem{Object: "bucket " + id, Reason: "is public on Supabase; add api.storage_objects to the public-read allowlist and a SELECT policy for bucket '" + name + "'"})
			}
		}
		return nil
	}); err != nil {
		return nil, fmt.Errorf("list buckets: %w", err)
	}
	rows, err = q.Query(ctx, `
SELECT o.bucket_id, o.name, coalesce(to_jsonb(o)->>'owner_id', to_jsonb(o)->>'owner', ''),
       coalesce(o.metadata->>'mimetype', 'application/octet-stream'), coalesce((o.metadata->>'size')::bigint, -1)
FROM storage.objects o
WHERE o.name IS NOT NULL AND o.name NOT LIKE '%/.emptyFolderPlaceholder' AND o.name <> '.emptyFolderPlaceholder'
ORDER BY 1, 2`)
	if err != nil {
		return nil, fmt.Errorf("list objects: %w", err)
	}
	var o StorageObject
	if _, err := pgx.ForEachRow(rows, []any{&o.Bucket, &o.Name, &o.Owner, &o.ContentType, &o.Size}, func() error {
		if _, ok := inv.Buckets[o.Bucket]; ok {
			inv.Objects = append(inv.Objects, o)
		}
		return nil
	}); err != nil {
		return nil, fmt.Errorf("list objects: %w", err)
	}
	rows, err = q.Query(ctx, `SELECT polname FROM pg_policy WHERE polrelid = 'storage.objects'::regclass ORDER BY 1`)
	if err != nil {
		return nil, fmt.Errorf("list storage policies: %w", err)
	}
	var policy string
	if _, err := pgx.ForEachRow(rows, []any{&policy}, func() error {
		inv.Problems = append(inv.Problems, Problem{Object: "storage policy " + policy, Reason: "write it as a policy on api.storage_objects (columns bucket, name, owner, size, content_type)"})
		return nil
	}); err != nil {
		return nil, fmt.Errorf("list storage policies: %w", err)
	}
	return inv, nil
}

// StorageCopy moves file bytes between the two storage APIs.
type StorageCopy struct {
	SupabaseURL, ServiceKey string
	DataAPIURL, ServerKey   string
	HTTP                    *http.Client
	// Existing maps bucket/name on the Data API to its size; a file already
	// there with the same size is skipped, so a copy can run again.
	Existing map[string]int64
	Buckets  map[string]string
	// Renew runs before each file, to extend the temporary policies.
	Renew func() error
}

// StorageResult is what a storage copy did.
type StorageResult struct {
	Copied, Skipped int
	Bytes           int64
	Failures        []Problem
}

// Copy copies each object in turn, recording a failure per file instead of
// stopping, except when the Data API refuses the server key or storage is
// off: every later file would fail the same way.
func (c StorageCopy) Copy(ctx context.Context, objects []StorageObject, say Progress) (*StorageResult, error) {
	if say == nil {
		say = func(string, ...any) {}
	}
	res := &StorageResult{}
	for _, o := range objects {
		bucket := c.Buckets[o.Bucket]
		if size, ok := c.Existing[bucket+"/"+o.Name]; ok && (o.Size < 0 || size == o.Size) {
			res.Skipped++
			continue
		}
		if c.Renew != nil {
			if err := c.Renew(); err != nil {
				return res, err
			}
		}
		say("Copying %s", o.Path())
		n, err := c.copyOne(ctx, o, bucket)
		var fatal *fatalStorageError
		switch {
		case errors.As(err, &fatal):
			return res, fatal.err
		case err != nil:
			res.Failures = append(res.Failures, Problem{Object: o.Path(), Reason: err.Error()})
		default:
			res.Copied++
			res.Bytes += n
		}
	}
	return res, nil
}

type fatalStorageError struct{ err error }

func (e *fatalStorageError) Error() string { return e.err.Error() }

func (c StorageCopy) copyOne(ctx context.Context, o StorageObject, bucket string) (int64, error) {
	get, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(c.SupabaseURL, "/")+"/storage/v1/object/authenticated/"+url.PathEscape(o.Bucket)+"/"+escapeObjectName(o.Name), nil)
	if err != nil {
		return 0, err
	}
	get.Header.Set("Authorization", "Bearer "+c.ServiceKey)
	get.Header.Set("apikey", c.ServiceKey)
	// The stored bytes, not a compressed copy: Go would otherwise ask for
	// gzip and drop the length when it unpacks the answer.
	get.Header.Set("Accept-Encoding", "identity")
	src, err := c.HTTP.Do(get)
	if err != nil {
		return 0, fmt.Errorf("download from Supabase: %w", err)
	}
	defer func() { _ = src.Body.Close() }()
	switch {
	case src.StatusCode == http.StatusUnauthorized || src.StatusCode == http.StatusForbidden:
		return 0, &fatalStorageError{fmt.Errorf("supabase refused the service-role key (HTTP %d)", src.StatusCode)}
	case src.StatusCode != http.StatusOK:
		return 0, fmt.Errorf("download from Supabase: HTTP %d", src.StatusCode)
	}
	// Uploads need a length; a chunked answer is read whole, up to the
	// largest object the Data API takes.
	upload, length := io.Reader(src.Body), src.ContentLength
	if length < 0 {
		data, err := io.ReadAll(io.LimitReader(src.Body, api.DataAPIStorageObjectMaxBytes+1))
		if err != nil {
			return 0, fmt.Errorf("download from Supabase: %w", err)
		}
		if int64(len(data)) > api.DataAPIStorageObjectMaxBytes {
			return 0, fmt.Errorf("over the Data API's %d-byte object limit", api.DataAPIStorageObjectMaxBytes)
		}
		upload, length = bytes.NewReader(data), int64(len(data))
	}
	put, err := http.NewRequestWithContext(ctx, http.MethodPut, strings.TrimRight(c.DataAPIURL, "/")+"/storage/v1/object/"+bucket+"/"+escapeObjectName(o.Name), upload)
	if err != nil {
		return 0, err
	}
	put.ContentLength = length
	put.Header.Set("Authorization", "Bearer "+c.ServerKey)
	put.Header.Set("Content-Type", o.ContentType)
	if o.Owner != "" {
		put.Header.Set("X-Gregale-Subject", o.Owner)
	}
	dst, err := c.HTTP.Do(put)
	if err != nil {
		return 0, fmt.Errorf("upload to the Data API: %w", err)
	}
	defer func() { _ = dst.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(dst.Body, 4096))
	switch {
	case dst.StatusCode < 300:
		return length, nil
	case dst.StatusCode == http.StatusUnauthorized, dst.StatusCode == http.StatusServiceUnavailable && strings.Contains(string(body), "storage_unavailable"):
		return 0, &fatalStorageError{fmt.Errorf("the Data API refused the upload (HTTP %d): %s", dst.StatusCode, strings.TrimSpace(string(body)))}
	case dst.StatusCode == http.StatusRequestEntityTooLarge:
		return 0, fmt.Errorf("%d bytes is over the Data API's object size limit (raise it with storage enable --max-object-bytes)", length)
	}
	return 0, fmt.Errorf("upload to the Data API: HTTP %d: %s", dst.StatusCode, strings.TrimSpace(string(body)))
}

func escapeObjectName(name string) string {
	parts := strings.Split(name, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return strings.Join(parts, "/")
}

// StorageRevokeSQL removes the copy's temporary policies.
const StorageRevokeSQL = `DROP POLICY IF EXISTS gregale_move_storage ON api.storage_objects;
DROP POLICY IF EXISTS gregale_move_storage_read ON api.storage_objects;
DROP POLICY IF EXISTS gregale_move_storage_insert ON api.storage_objects;
DROP POLICY IF EXISTS gregale_move_storage_update ON api.storage_objects`

// StorageGrantSQL lets server-key requests read, add and replace
// storage_objects rows for the copy, whatever the owner's policies say,
// until the deadline: a copy that dies without removing them leaves
// policies that stop granting on their own. The copy renews the deadline as
// it goes. Removals are never granted.
func StorageGrantSQL(until time.Time) string {
	// Only the owner's own server keys (rotation slots a and b), never apid's
	// MCP slot m or a listed agent, and only until the window ends. The
	// runtime does not tell the CLI which slot its key is in, so the owner's
	// other rotation key shares the window.
	claims := "nullif(current_setting('request.jwt.claims', true), '')::jsonb"
	condition := fmt.Sprintf("(%[1]s ->> 'gregale_access') = 'server' AND (%[1]s ->> 'gregale_server_key') IN ('a', 'b') AND (%[1]s -> 'gregale_agent') IS NULL AND statement_timestamp() < %[2]s::timestamptz", claims, literal(until.UTC().Format(time.RFC3339)))
	return StorageRevokeSQL + ";\n" +
		"CREATE POLICY gregale_move_storage_read ON api.storage_objects FOR SELECT USING (" + condition + ");\n" +
		"CREATE POLICY gregale_move_storage_insert ON api.storage_objects FOR INSERT WITH CHECK (" + condition + ");\n" +
		"CREATE POLICY gregale_move_storage_update ON api.storage_objects FOR UPDATE USING (" + condition + ") WITH CHECK (" + condition + ")"
}

// ExistingObjects reads what the Data API already stores, as the owner.
func ExistingObjects(ctx context.Context, conn *pgx.Conn) (map[string]int64, error) {
	rows, err := conn.Query(ctx, `SELECT bucket || '/' || name, size FROM api.storage_objects`)
	if err != nil {
		return nil, fmt.Errorf("read api.storage_objects (turn storage on with gregale data-api storage enable first): %w", err)
	}
	out := map[string]int64{}
	var key string
	var size int64
	if _, err := pgx.ForEachRow(rows, []any{&key, &size}, func() error {
		out[key] = size
		return nil
	}); err != nil {
		return nil, fmt.Errorf("read api.storage_objects: %w", err)
	}
	return out, nil
}
