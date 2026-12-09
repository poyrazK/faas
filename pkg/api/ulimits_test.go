package api_test

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestValidateUlimits(t *testing.T) {
	for _, tc := range []struct {
		name    string
		limits  []api.Ulimit
		wantErr string
	}{
		{name: "none"},
		{name: "valid", limits: []api.Ulimit{{Name: "memlock", Soft: -1, Hard: -1}, {Name: "nofile", Soft: 65536, Hard: 1 << 20}, {Name: "nproc", Soft: 4096, Hard: 8192}}},
		{name: "unknown", limits: []api.Ulimit{{Name: "as", Soft: 1, Hard: 1}}, wantErr: `ulimits "as" is not a ulimit`},
		{name: "unsorted", limits: []api.Ulimit{{Name: "nproc", Soft: 1, Hard: 1}, {Name: "core", Soft: 1, Hard: 1}}, wantErr: "sorted by name"},
		{name: "duplicate", limits: []api.Ulimit{{Name: "core", Soft: 1, Hard: 1}, {Name: "core", Soft: 1, Hard: 1}}, wantErr: "each once"},
		{name: "below -1", limits: []api.Ulimit{{Name: "core", Soft: -2, Hard: 1}}, wantErr: "-1 (unlimited) or more"},
		{name: "nofile unlimited", limits: []api.Ulimit{{Name: "nofile", Soft: 1, Hard: -1}}, wantErr: "nofile cannot be unlimited"},
		{name: "nofile above nr_open", limits: []api.Ulimit{{Name: "nofile", Soft: 1, Hard: api.GuestOpenFilesHardLimit + 1}}, wantErr: "above the kernel's"},
		{name: "soft above hard", limits: []api.Ulimit{{Name: "stack", Soft: 10, Hard: 5}}, wantErr: "above its hard limit"},
		{name: "soft unlimited hard bounded", limits: []api.Ulimit{{Name: "stack", Soft: -1, Hard: 5}}, wantErr: "above its hard limit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := api.ValidateUlimits("ulimits", tc.limits)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("ValidateUlimits() = %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("ValidateUlimits() = %v, want %q", err, tc.wantErr)
			}
		})
	}
	if err := api.ValidateUlimits("build.ulimits", []api.Ulimit{{Name: "x"}}); err == nil || !strings.HasPrefix(err.Error(), "build.ulimits ") {
		t.Fatalf("key prefix: %v", err)
	}
}
