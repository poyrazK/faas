package main

import (
	"reflect"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxBucketFlags(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want api.SandboxBucket
		ok   bool
	}{
		{"web/data:/data", api.SandboxBucket{App: "web", Bucket: "data", MountPath: "/data"}, true},
		{"web@staging/data/sets/imagenet/:/mnt/sets", api.SandboxBucket{App: "web", Environment: "staging", Bucket: "data", Prefix: "sets/imagenet/", MountPath: "/mnt/sets"}, true},
		{"web/data/a:/b/:/data", api.SandboxBucket{App: "web", Bucket: "data", Prefix: "a:/b/", MountPath: "/data"}, true},
		{"web/data/part:/data", api.SandboxBucket{}, false},
		{"web/data", api.SandboxBucket{}, false},
		{"web:/data", api.SandboxBucket{}, false},
		{"web/data:/etc", api.SandboxBucket{}, false},
	} {
		got, err := sandboxBucketFlags([]string{tc.in}, nil)
		if (err == nil) != tc.ok || tc.ok && !reflect.DeepEqual(got, []api.SandboxBucket{tc.want}) {
			t.Errorf("%s: %+v, %v", tc.in, got, err)
		}
	}
	if _, err := sandboxBucketFlags([]string{"web/data:/data"}, []api.SandboxVolumeAttach{{Volume: "v", MountPath: "/data/x"}}); err == nil {
		t.Error("a volume inside a bucket's folder was allowed")
	}
}
