package gregalemanifest

import (
	"testing"
	"testing/fstest"
)

func TestHasSourceManifest(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files fstest.MapFS
		want  bool
	}{
		{"missing", fstest.MapFS{"app/index.js": {}}, false},
		{"workload", fstest.MapFS{"app/gregale.yaml": {}}, true},
		{"fallback", fstest.MapFS{"app/index.js": {}, "gregale.toml": {}}, true},
		{"directory", fstest.MapFS{"app/gregale.yml/index.js": {}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := HasSourceManifest(tc.files, "app")
			if err != nil || got != tc.want {
				t.Fatalf("got %t, %v", got, err)
			}
		})
	}
}
