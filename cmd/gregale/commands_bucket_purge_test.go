package main_test

import (
	"context"
	"strings"
	"testing"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

type fakeBucketEmptyClient struct {
	keys    []string
	deleted []string
}

func (f *fakeBucketEmptyClient) ListBucketObjects(_ context.Context, _, _, prefix, cursor string, _ int) (api.BucketObjectPage, error) {
	var page api.BucketObjectPage
	for _, key := range f.keys {
		if strings.HasPrefix(key, prefix) && key > cursor && len(page.Items) < 2 {
			page.Items = append(page.Items, api.BucketObject{Key: key})
		}
	}
	if len(page.Items) == 2 {
		page.NextCursor = page.Items[1].Key
	}
	return page, nil
}

func (f *fakeBucketEmptyClient) DeleteBucketObject(_ context.Context, _, _, key string) error {
	f.deleted = append(f.deleted, key)
	return nil
}

// Prod hunt r86: one command empties a bucket (or a prefix) across pages.
func TestEmptyBucket(t *testing.T) {
	tests := []struct {
		name        string
		prefix      string
		confirmed   bool
		wantMatched int
		wantDeleted []string
	}{
		{name: "dry run counts every page", wantMatched: 5},
		{name: "deletes across pages", confirmed: true, wantMatched: 5, wantDeleted: []string{"a/1", "a/2", "a/3", "b/1", "c"}},
		{name: "prefix only", prefix: "a/", confirmed: true, wantMatched: 3, wantDeleted: []string{"a/1", "a/2", "a/3"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := &fakeBucketEmptyClient{keys: []string{"a/1", "a/2", "a/3", "b/1", "c"}}
			deleted, matched, err := main.EmptyBucket(t.Context(), client, "app", "bucket", tt.prefix, tt.confirmed)
			if err != nil {
				t.Fatal(err)
			}
			if matched != tt.wantMatched || deleted != len(tt.wantDeleted) || strings.Join(client.deleted, ",") != strings.Join(tt.wantDeleted, ",") {
				t.Fatalf("matched %d deleted %d %v; want %d %v", matched, deleted, client.deleted, tt.wantMatched, tt.wantDeleted)
			}
		})
	}
}
