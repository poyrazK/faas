package objectnode

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/objectchecksum"
	bolt "go.etcd.io/bbolt"
)

func TestIndexedListPartsBoundsSourceReads(t *testing.T) {
	s := testStore(t)
	policy := objectchecksum.Policy{Algorithm: "SHA256", Type: objectchecksum.Composite}
	u := newMultipart(t, s, policy)
	for _, number := range []int32{2, 9, 10, 12, 9999, 10000} {
		multipartPart(t, s, u, number, []byte("original"))
	}
	for number := int32(100); number < 132; number++ {
		multipartPart(t, s, u, number, []byte("original"))
	}
	replacement := multipartPart(t, s, u, 10, []byte("replacement"))
	other := newMultipart(t, s, objectchecksum.Policy{})
	multipartPart(t, s, other, 13, []byte("other upload"))

	for _, tc := range []struct {
		marker    int32
		limit     int
		want      []int32
		truncated bool
		examined  uint64
	}{
		{marker: 8, limit: 1, want: []int32{9}, truncated: true, examined: 2},
		{marker: 9, limit: 1, want: []int32{10}, truncated: true, examined: 2},
		{marker: 10, limit: 1, want: []int32{12}, truncated: true, examined: 2},
		{marker: 9999, limit: 1, want: []int32{10000}, examined: 1},
		{marker: 10000, limit: 1},
		{marker: 9, limit: 0},
	} {
		before, err := s.CatalogIndexStatus()
		if err != nil {
			t.Fatal(err)
		}
		page, _, err := s.ListPartsWithReplicaSnapshot(u.Bucket, u.Key, u.ID, tc.marker, tc.limit)
		if err != nil || page.Checksum != policy || page.Truncated != tc.truncated || len(page.Parts) != len(tc.want) {
			t.Fatal("unexpected part page", tc, page, err)
		}
		for i, part := range page.Parts {
			if part.Number != tc.want[i] || part.Number == 10 && (part.Object.ID != replacement.Object.ID ||
				part.Object.ETag != replacement.Object.ETag || part.Object.Checksum != replacement.Object.Checksum) {
				t.Fatal("unexpected part in the page", tc, part)
			}
		}
		after, err := s.CatalogIndexStatus()
		if err != nil || after.ListExamined-before.ListExamined != tc.examined {
			t.Fatal("unexpected number of durable part reads", tc, before, after, err)
		}
	}
}

func TestIndexedListPartsRejectsStaleProjection(t *testing.T) {
	for _, mode := range []string{"missing", "stale"} {
		t.Run(mode, func(t *testing.T) {
			s := testStore(t)
			u := newMultipart(t, s, objectchecksum.Policy{})
			multipartPart(t, s, u, 2, []byte("first"))
			multipartPart(t, s, u, 10, []byte("second"))
			multipartPart(t, s, u, 12, []byte("lookahead"))
			if err := s.catalogIndex.db.Update(func(tx *bolt.Tx) error {
				index := tx.Bucket([]byte(usagePartsBucket))
				firstKey := []byte(u.ID + ":" + fmtSequence(2))
				if mode == "missing" {
					return index.Delete(firstKey)
				}
				stale := slices.Clone(index.Get(firstKey))
				return index.Put([]byte(u.ID+":"+fmtSequence(12)), stale)
			}); err != nil {
				t.Fatal(err)
			}
			parts, truncated, err := s.ListParts(u.Bucket, u.Key, u.ID, 9, 1)
			if !errors.Is(err, ErrCatalogIndex) || len(parts) != 0 || truncated {
				t.Fatal("listing served a page from a stale part index", parts, truncated, err)
			}
			status, err := s.CatalogIndexStatus()
			if err != nil || status.Ready || status.Failures != 1 {
				t.Fatal("the stale part index remained ready", status, err)
			}
		})
	}
}

func TestIndexedMultipartListingBoundsWorkAndPreservesMarkers(t *testing.T) {
	s := testStore(t)
	const bucket, other = "test-bucket", "other-bucket"
	create := func(bucket, key string) MultipartUpload {
		t.Helper()
		u, err := s.CreateMultipart(bucket, key, MultipartOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return u
	}
	old := create(bucket, "prefix/old-generation")
	if err := s.AbortMultipart(bucket, old.Key, old.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteBucket(bucket); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateBucket(bucket); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateBucket(other); err != nil {
		t.Fatal(err)
	}
	for range 8 {
		create(other, "prefix/other")
		tombstone := create(bucket, "prefix/aborted")
		if err := s.AbortMultipart(bucket, tombstone.Key, tombstone.ID); err != nil {
			t.Fatal(err)
		}
	}
	const sharedKey = "prefix/shared"
	a, b := create(bucket, sharedKey), create(bucket, sharedKey)
	last := create(bucket, "prefix/z")
	create(bucket, "outside-prefix")
	expired := create(bucket, "prefix/expired")
	if a.Generation == old.Generation {
		t.Fatal("bucket recreation reused the old generation", a.Generation)
	}
	now := time.Now().UTC()
	expired.CreatedAt, expired.ExpiresAt = now.Add(-2*time.Hour), now.Add(-time.Hour)
	s.mu.Lock()
	err := s.writeMultipart(expired)
	s.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}

	sameKey := []string{a.ID, b.ID}
	slices.Sort(sameKey)
	want := []string{sameKey[0], sameKey[1], last.ID}
	req := MultipartListRequest{Prefix: "prefix/", Limit: 1}
	for i, wantID := range want {
		before, err := s.CatalogIndexStatus()
		if err != nil {
			t.Fatal(err)
		}
		items, truncated, err := s.ListMultipart(t.Context(), bucket, req)
		if err != nil || len(items) != 1 || items[0].ID != wantID || truncated != (i < len(want)-1) {
			t.Fatal("unexpected multipart page", req, items, truncated, err)
		}
		after, err := s.CatalogIndexStatus()
		if err != nil || after.ListExamined-before.ListExamined != 5 {
			t.Fatal("listing read outside the current generation's five indexed sessions", before, after, err)
		}
		req.KeyMarker, req.UploadMarker = items[0].Key, items[0].ID
	}
	items, truncated, err := s.ListMultipart(t.Context(), bucket, MultipartListRequest{KeyMarker: sharedKey, Prefix: "prefix/", Limit: 1})
	if err != nil || len(items) != 1 || items[0].ID != last.ID || truncated {
		t.Fatal("key-only marker did not skip every upload for that key", items, truncated, err)
	}
}

func TestIndexedMultipartListingRejectsStaleMembership(t *testing.T) {
	for _, mode := range []string{"missing", "foreign"} {
		t.Run(mode, func(t *testing.T) {
			s := testStore(t)
			u, err := s.CreateMultipart("test-bucket", "key", MultipartOptions{})
			if err != nil {
				t.Fatal(err)
			}
			var foreign MultipartUpload
			if mode == "foreign" {
				if err := s.CreateBucket("other-bucket"); err != nil {
					t.Fatal(err)
				}
				foreign, err = s.CreateMultipart("other-bucket", "key", MultipartOptions{})
				if err != nil {
					t.Fatal(err)
				}
			}
			scope := catalogScope(nameHash(u.Bucket), u.Generation)
			if err := s.catalogIndex.db.Update(func(tx *bolt.Tx) error {
				members := tx.Bucket([]byte(usageMembersBucket)).Bucket([]byte(scope))
				if err := members.Delete([]byte(u.ID)); err != nil {
					return err
				}
				if mode == "foreign" {
					return members.Put([]byte(foreign.ID), []byte(foreign.ID))
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			items, truncated, err := s.ListMultipart(t.Context(), u.Bucket, MultipartListRequest{Limit: 1})
			if !errors.Is(err, ErrCatalogIndex) || len(items) != 0 || truncated {
				t.Fatal("listing served an incomplete or foreign page", items, truncated, err)
			}
			status, err := s.CatalogIndexStatus()
			if err != nil || status.Ready || status.Failures != 1 {
				t.Fatal("listing left the stale projection ready", status, err)
			}
		})
	}
}
