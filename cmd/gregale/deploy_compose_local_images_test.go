package main_test

import (
	"reflect"
	"strings"
	"testing"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// adr: 20261130140000

const localImagesComposeConfig = `{
  "name": "shop",
  "services": {
    "api":    {"build": {"context": "/src/api"}},
    "admin":  {"build": {"context": "/src/admin"}, "image": "acme/admin:dev"},
    "web":    {"image": "local/web:dev"},
    "proxy":  {"image": "nginx:1.27"},
    "db":     {"image": "local/postgres:17"},
    "worker": {"build": null, "image": "local/worker:dev"}
  }
}`

func TestPlanComposeLocalImages(t *testing.T) {
	onlyLocal := func(image string) bool { return strings.HasPrefix(image, "local/") }
	cases := []struct {
		name          string
		only, exclude []string
		want          []main.ComposeLocalImage
	}{
		{
			name: "built services and local-only tags; registry images and datastores stay",
			want: []main.ComposeLocalImage{
				{Service: "admin", Image: "acme/admin:dev", Build: true},
				{Service: "api", Image: "shop-api", Build: true},
				{Service: "web", Image: "local/web:dev"},
				{Service: "worker", Image: "local/worker:dev"},
			},
		},
		{
			name: "--only selects",
			only: []string{"WEB", "api"},
			want: []main.ComposeLocalImage{{Service: "api", Image: "shop-api", Build: true}, {Service: "web", Image: "local/web:dev"}},
		},
		{
			name:    "--exclude removes",
			exclude: []string{"admin", "worker"},
			want:    []main.ComposeLocalImage{{Service: "api", Image: "shop-api", Build: true}, {Service: "web", Image: "local/web:dev"}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := main.PlanComposeLocalImages([]byte(localImagesComposeConfig), tc.only, tc.exclude, onlyLocal)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("plan = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// An apid without --local-images ignores the field and marks nothing; the
// CLI must stop before uploading.
func TestLocalImagesPlanProblem(t *testing.T) {
	plan := api.PlanResponse{Workloads: []api.PlanWorkload{
		{Name: "api", ImageSource: api.PlanImageSourceLocalUpload},
		{Name: "web"},
	}}
	if err := main.LocalImagesPlanProblem(plan, "api"); err != nil {
		t.Fatalf("marked service refused: %v", err)
	}
	err := main.LocalImagesPlanProblem(plan, "api", "web")
	if err == nil || !strings.Contains(err.Error(), "web") || !strings.Contains(err.Error(), "nothing was uploaded") {
		t.Fatalf("unmarked service: %v", err)
	}
}

func TestLocalImagesFlagProblem(t *testing.T) {
	// Atomic releases and the project preview work with local images
	// (ADR-20261130140000 amendment 1).
	for _, flag := range []string{"only", "atomic", "safe", "verify", "migrate", "workers", "stabilize", "progressive", "dry-run", "diff"} {
		if err := main.LocalImagesFlagProblem(map[string]bool{"local-images": true, flag: true}); err != nil {
			t.Fatalf("--%s refused: %v", flag, err)
		}
	}
	err := main.LocalImagesFlagProblem(map[string]bool{"local-images": true, "image": true, "server-diff": true})
	if err == nil || !strings.Contains(err.Error(), "--image, --server-diff") {
		t.Fatalf("conflicts: %v", err)
	}
}
