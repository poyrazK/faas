package reposcan

import (
	"reflect"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// ADR-20261208170000: a service's ulimits reach its workload; a value the
// guest cannot set is a warning and is left out, as the whole key was before.
func TestComposeServiceUlimits(t *testing.T) {
	for _, tc := range []struct {
		name, ulimits string
		want          []api.Ulimit
		warning       string
	}{
		{"mapping and pair forms", "{nproc: 4096, memlock: {soft: -1, hard: -1}, nofile: {soft: 1024, hard: 65536}}",
			[]api.Ulimit{{Name: "memlock", Soft: -1, Hard: -1}, {Name: "nofile", Soft: 1024, Hard: 65536}, {Name: "nproc", Soft: 4096, Hard: 4096}}, ""},
		{"interpolated", "{nofile: \"${NOFILE:-2048}\"}", []api.Ulimit{{Name: "nofile", Soft: 2048, Hard: 2048}}, ""},
		{"unknown name", "{files: 1}", nil, `ulimits ignored: ulimits "files" is not a ulimit`},
		{"nofile unlimited", "{nofile: -1}", nil, "ulimits ignored: ulimits.nofile cannot be unlimited"},
		{"list form", "[nofile]", nil, "ulimits ignored: it must be a mapping"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := "services:\n  search:\n    image: docker.io/library/nginx:1.27\n    ports: [80]\n    ulimits: " + tc.ulimits + "\n"
			result, err := scanCompose(t, body)
			if err != nil {
				t.Fatal(err)
			}
			if got := composeBuildWorkload(t, result, "search").Ulimits; !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("Ulimits = %+v, want %+v", got, tc.want)
			}
			if tc.warning != "" && !containsWarning(result.Warnings, tc.warning) {
				t.Fatalf("warnings %q lack %q", result.Warnings, tc.warning)
			}
			for _, warning := range result.Warnings {
				if tc.warning == "" && strings.Contains(warning, "ulimits") {
					t.Errorf("unexpected warning %q", warning)
				}
			}
			if plan := PlanWorkload(composeBuildWorkload(t, result, "search")); !reflect.DeepEqual(plan.Ulimits, tc.want) {
				t.Fatalf("plan Ulimits = %+v", plan.Ulimits)
			}
		})
	}
}
