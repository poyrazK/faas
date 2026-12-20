package main

import (
	"context"
	"reflect"
	"testing"

	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
)

type bucketCounts map[string]state.ObjectBucketPlacementCount

func (c bucketCounts) ObjectBucketPlacementCounts(_ context.Context, _ string, _ []string) (map[string]state.ObjectBucketPlacementCount, error) {
	return c, nil
}

func TestObjectStorageHeadroomReportsPlacementPools(t *testing.T) {
	backend := func(id, region string, limit int64) objectstorage.BackendConfig {
		return objectstorage.BackendConfig{ID: id, Region: region, Driver: "fake", Namespace: id,
			Endpoint: "https://s3.example.test", S3Region: region, MaxBuckets: limit}
	}
	registry, err := objectstorage.NewRegistry(objectstorage.Config{
		DefaultRegion: "us-east-1",
		Defaults:      map[string]string{"us-west-2": "west"},
		Pools:         map[string][]string{"us-east-1": {"east", "east-overflow"}},
		Backends: []objectstorage.BackendConfig{
			backend("east", "us-east-1", 95), backend("east-overflow", "us-east-1", 95),
			backend("retired", "us-east-1", 95), backend("west", "us-west-2", 0),
		},
	}, func(string) string { return "" }, map[string]objectstorage.Factory{
		"fake": func(objectstorage.BackendConfig, func(string) string) (objectstorage.Provider, error) {
			return listingProvider{}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	counts := bucketCounts{"east": {Buckets: 98}, "east-overflow": {Buckets: 94}, "retired": {Buckets: 50}, "west": {Buckets: 1}}
	used, err := readObjectStorageHeadroom(t.Context(), registry, counts)
	if err != nil {
		t.Fatal(err)
	}
	limit, zero, one := int64(95), int64(0), int64(1)
	want := []objectStorageHeadroom{
		{Region: "us-east-1", Backends: []objectBackendHeadroom{
			{ID: "east", Used: 98, Limit: &limit, Remaining: &zero},
			{ID: "east-overflow", Used: 94, Limit: &limit, Remaining: &one},
		}},
		{Region: "us-west-2", Backends: []objectBackendHeadroom{{ID: "west", Used: 1}}},
	}
	if !reflect.DeepEqual(used, want) {
		t.Fatalf("placement capacity = %#v, want %#v", used, want)
	}
	counts["east-overflow"] = state.ObjectBucketPlacementCount{Buckets: 95}
	full, err := readObjectStorageHeadroom(t.Context(), registry, counts)
	if err != nil || !full[0].Full || full[1].Full {
		t.Fatalf("full regions = %#v, error %v", full, err)
	}
}

// adr: 20261220081023
func TestObjectStorageHeadroomReportsTheVersionedPool(t *testing.T) {
	backend := func(id, versioning string, limit int64) objectstorage.BackendConfig {
		return objectstorage.BackendConfig{ID: id, Region: "us-east-1", Driver: "s3", Namespace: "project",
			Endpoint: "https://s3.example.test", S3Region: "us-east-1", AccessKeyEnv: "KEY", SecretKeyEnv: "SECRET", Versioning: versioning, MaxBuckets: limit}
	}
	registry, err := objectstorage.NewRegistry(objectstorage.Config{
		DefaultRegion:  "us-east-1",
		Defaults:       map[string]string{"us-east-1": "ovh"},
		VersionedPools: map[string][]string{"us-east-1": {"ovh-versioned"}},
		Backends:       []objectstorage.BackendConfig{backend("ovh", objectstorage.BackendVersioningUnsupported, 750), backend("ovh-versioned", objectstorage.BackendVersioningAlways, 200)},
	}, func(string) string { return "value" }, map[string]objectstorage.Factory{"s3": objectstorage.NewS3})
	if err != nil {
		t.Fatal(err)
	}
	report, err := readObjectStorageHeadroom(t.Context(), registry, bucketCounts{"ovh": {Buckets: 17}, "ovh-versioned": {Buckets: 200}})
	if err != nil {
		t.Fatal(err)
	}
	plain, versioned, zero, left := int64(750), int64(200), int64(0), int64(733)
	want := []objectStorageHeadroom{
		{Region: "us-east-1", Backends: []objectBackendHeadroom{{ID: "ovh", Used: 17, Limit: &plain, Remaining: &left}}},
		{Region: "us-east-1", Pool: "versioned", Full: true, Backends: []objectBackendHeadroom{{ID: "ovh-versioned", Used: 200, Limit: &versioned, Remaining: &zero}}},
	}
	if !reflect.DeepEqual(report, want) {
		t.Fatalf("headroom = %#v, want %#v", report, want)
	}
}
