package api_test

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestDataAPIDefaultPoolSharesTheRuntimeThreshold(t *testing.T) {
	if api.DataAPILargeDefaultPoolMinMemoryBytes != api.DataAPILargePoolMinRAMMB<<20 {
		t.Fatal("the runtime's memory threshold must be the CLI's RAM threshold, so the runtime never runs a pool the CLI did not declare")
	}
	for _, tc := range []struct{ ram, want int }{{0, 2}, {256, 2}, {api.DataAPILargePoolMinRAMMB - 1, 2}, {api.DataAPILargePoolMinRAMMB, 4}, {512, 4}, {2048, 4}} {
		if got := api.DataAPIDefaultPool(tc.ram); got != tc.want {
			t.Errorf("DataAPIDefaultPool(%d) = %d, want %d", tc.ram, got, tc.want)
		}
	}
}

func TestDataAPIPerInstanceAfterRAMChange(t *testing.T) {
	for _, tc := range []struct {
		name                string
		stored, oldRAM, ram int
		want                int
		ok                  bool
	}{
		{"a default follows the RAM up", 4, 256, 512, 6, true},
		{"a default follows the RAM down", 6, 512, 256, 4, true},
		{"the same default size changes nothing", 6, 512, 1024, 0, false},
		{"an owner's value stays", 10, 512, 256, 0, false},
		{"a small app's value for a pool of four stays", 6, 256, 512, 0, false},
		{"no declared value stays undeclared", 0, 256, 512, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want, ok := api.DataAPIPerInstanceAfterRAMChange(tc.stored, tc.oldRAM, tc.ram)
			if want != tc.want || ok != tc.ok {
				t.Fatalf("got %d %v, want %d %v", want, ok, tc.want, tc.ok)
			}
		})
	}
	for _, v := range []int{4, 6} {
		if !api.IsDataAPIDefaultPerInstanceConcurrency(v) {
			t.Errorf("%d is a CLI default", v)
		}
	}
	if api.IsDataAPIDefaultPerInstanceConcurrency(5) {
		t.Error("5 is an owner's value")
	}
}
