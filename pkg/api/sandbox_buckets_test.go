package api_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestNormalizeSandboxBuckets(t *testing.T) {
	ok := api.SandboxBucket{App: "web", Bucket: "data", Prefix: "sets/", MountPath: "/data"}
	got, problem := api.NormalizeSandboxBuckets([]api.SandboxBucket{ok, {App: "web", Environment: "staging", Bucket: "data", MountPath: "/staging", LastError: "limit"}},
		[]api.SandboxVolumeAttach{{Volume: "v", MountPath: "/cache"}})
	want := []api.SandboxBucket{{App: "web", Environment: "default", Bucket: "data", Prefix: "sets/", MountPath: "/data"},
		{App: "web", Environment: "staging", Bucket: "data", MountPath: "/staging"}}
	if problem != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, %+v", got, problem)
	}
	for name, change := range map[string]func(*api.SandboxBucket){
		"app":               func(b *api.SandboxBucket) { b.App = "Not An App" },
		"no bucket":         func(b *api.SandboxBucket) { b.Bucket = "" },
		"prefix unfinished": func(b *api.SandboxBucket) { b.Prefix = "sets" },
		"prefix absolute":   func(b *api.SandboxBucket) { b.Prefix = "/sets/" },
		"prefix control":    func(b *api.SandboxBucket) { b.Prefix = "a\x00/" },
		"prefix not UTF-8":  func(b *api.SandboxBucket) { b.Prefix = "\xff/" },
		"prefix long":       func(b *api.SandboxBucket) { b.Prefix = strings.Repeat("a", api.SandboxBucketPrefixMaxBytes) + "/" },
		"system path":       func(b *api.SandboxBucket) { b.MountPath = "/etc" },
		"workspace":         func(b *api.SandboxBucket) { b.MountPath = "/workspace/data" },
		"inside a volume":   func(b *api.SandboxBucket) { b.MountPath = "/cache/data" },
	} {
		b := ok
		change(&b)
		if _, problem := api.NormalizeSandboxBuckets([]api.SandboxBucket{b}, []api.SandboxVolumeAttach{{Volume: "v", MountPath: "/cache"}}); problem == nil {
			t.Errorf("%s: %+v was allowed", name, b)
		}
	}
	nested := ok
	nested.MountPath = "/data/more"
	if _, problem := api.NormalizeSandboxBuckets([]api.SandboxBucket{ok, nested}, nil); problem == nil {
		t.Error("nested folders were allowed")
	}
}
