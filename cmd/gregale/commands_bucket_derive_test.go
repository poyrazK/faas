package main

import (
	"context"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

const deriveTestBucket = "8a3c4a52-0b1e-4c7c-9d60-2f6f4a0e9c11"

func TestParseBucketDeriveArgs(t *testing.T) {
	for _, tc := range []struct {
		args []string
		ok   bool
		want bucketDeriveArgs
	}{
		{[]string{"list", "my-api", deriveTestBucket}, true, bucketDeriveArgs{verb: "list", app: "my-api", bucket: deriveTestBucket}},
		{[]string{"set", "my-api", deriveTestBucket, "rules.json"}, true, bucketDeriveArgs{verb: "set", app: "my-api", bucket: deriveTestBucket, file: "rules.json"}},
		{[]string{"delete", "my-api", deriveTestBucket, "thumbs"}, true, bucketDeriveArgs{verb: "delete", app: "my-api", bucket: deriveTestBucket, rule: "thumbs"}},
		{[]string{"purge", "my-api", deriveTestBucket, "thumbs", "--source", "cat.png", "--dry-run"}, true, bucketDeriveArgs{verb: "purge", app: "my-api", bucket: deriveTestBucket, rule: "thumbs", source: "cat.png", dryRun: true}},
		{[]string{"list", "my-api", "not-a-uuid"}, false, bucketDeriveArgs{}},
		{[]string{"list", "my-api", deriveTestBucket, "--dry-run"}, false, bucketDeriveArgs{}},
		{[]string{"set", "my-api", deriveTestBucket}, false, bucketDeriveArgs{}},
		{[]string{"purge", "my-api", deriveTestBucket, "thumbs", "--force"}, false, bucketDeriveArgs{}},
		{[]string{"rename", "my-api", deriveTestBucket}, false, bucketDeriveArgs{}},
	} {
		got, ok := parseBucketDeriveArgs(tc.args)
		if ok != tc.ok || ok && got != tc.want {
			t.Errorf("parse(%v) = %+v %v, want %+v %v", tc.args, got, ok, tc.want, tc.ok)
		}
	}
}

func TestDecodeBucketDeriveFile(t *testing.T) {
	rules, err := decodeBucketDeriveFile(strings.NewReader(`{"rules":[{"name":"thumbs","pattern":"w{width}/{key...}","route":"/_derive/thumb","source":"{key}","values":{"width":["100","200"]}}]}`))
	if err != nil || len(rules) != 1 || rules[0].Values["width"][1] != "200" {
		t.Fatalf("decode = %+v %v", rules, err)
	}
	for _, bad := range []string{`{}`, `{"rules":[{"name":"x","pattern":"plain","route":"/r"}]}`, `{"rules":[],"extra":1}`, `{"rules":[]} {}`} {
		if _, err := decodeBucketDeriveFile(strings.NewReader(bad)); err == nil {
			t.Errorf("decode(%s) succeeded", bad)
		}
	}
}

type fakeDeriveClient struct {
	put     api.ObjectDeriveRulesRequest
	purge   api.ObjectDerivePurgeRequest
	deleted string
}

func (f *fakeDeriveClient) ListObjectDeriveRules(context.Context, string, string) (api.ObjectDeriveRules, error) {
	return api.ObjectDeriveRules{BucketID: deriveTestBucket}, nil
}
func (f *fakeDeriveClient) PutObjectDeriveRules(_ context.Context, _, _ string, req api.ObjectDeriveRulesRequest) (api.ObjectDeriveRules, error) {
	f.put = req
	return api.ObjectDeriveRules{Rules: req.Rules}, nil
}
func (f *fakeDeriveClient) DeleteObjectDeriveRule(_ context.Context, _, _, rule string) error {
	f.deleted = rule
	return nil
}
func (f *fakeDeriveClient) PurgeObjectDeriveRule(_ context.Context, _, _, rule string, req api.ObjectDerivePurgeRequest) (api.ObjectDerivePurgeResult, error) {
	f.purge = req
	return api.ObjectDerivePurgeResult{Rule: rule, DryRun: req.DryRun}, nil
}

func TestRunBucketDeriveSetsAPIOwnedRules(t *testing.T) {
	f := &fakeDeriveClient{}
	rules := []api.ObjectDeriveRule{{Name: "thumbs", Pattern: "w{w}/{key...}", Route: "/r"}}
	if _, err := runBucketDerive(context.Background(), f, bucketDeriveArgs{verb: "set", app: "a", bucket: deriveTestBucket}, rules); err != nil {
		t.Fatal(err)
	}
	if f.put.ManagedBy != api.ObjectDeriveManagedByAPI || len(f.put.Rules) != 1 {
		t.Fatalf("put = %+v", f.put)
	}
	if _, err := runBucketDerive(context.Background(), f, bucketDeriveArgs{verb: "delete", app: "a", bucket: deriveTestBucket, rule: "thumbs"}, nil); err != nil || f.deleted != "thumbs" {
		t.Fatalf("delete = %q %v", f.deleted, err)
	}
	out, err := runBucketDerive(context.Background(), f, bucketDeriveArgs{verb: "purge", app: "a", bucket: deriveTestBucket, rule: "thumbs", source: "cat.png", dryRun: true}, nil)
	if err != nil || !f.purge.DryRun || f.purge.Source != "cat.png" || out.(api.ObjectDerivePurgeResult).Rule != "thumbs" {
		t.Fatalf("purge = %+v %+v %v", f.purge, out, err)
	}
}

// pagedDeriveClient answers purge pages from a fixed list of keys.
type pagedDeriveClient struct {
	fakeDeriveClient
	keys  []string
	calls []string
}

func (f *pagedDeriveClient) PurgeObjectDeriveRule(_ context.Context, _, _, rule string, req api.ObjectDerivePurgeRequest) (api.ObjectDerivePurgeResult, error) {
	f.calls = append(f.calls, req.After)
	out := api.ObjectDerivePurgeResult{Rule: rule, Keys: []string{}}
	for _, k := range f.keys {
		if k > req.After && len(out.Keys) < 2 {
			out.Keys = append(out.Keys, k)
		}
	}
	out.Deleted, out.Skipped = len(out.Keys), 1
	if n := len(out.Keys); n > 0 && out.Keys[n-1] != f.keys[len(f.keys)-1] {
		out.Truncated, out.Next = true, out.Keys[n-1]
	}
	return out, nil
}

func TestPurgeBucketDeriveFollowsTheCursor(t *testing.T) {
	f := &pagedDeriveClient{keys: []string{"a", "b", "c", "d", "e"}}
	out, err := purgeBucketDerive(context.Background(), f, bucketDeriveArgs{verb: "purge", app: "a", bucket: deriveTestBucket, rule: "thumbs"})
	if err != nil || out.Deleted != 5 || out.Skipped != 3 || len(out.Keys) != 5 || out.Truncated {
		t.Fatalf("purge = %+v %v", out, err)
	}
	if strings.Join(f.calls, ",") != ",b,d" {
		t.Fatalf("cursors = %q", f.calls)
	}
}
