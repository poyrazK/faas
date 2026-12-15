package state

import (
	"slices"
	"testing"
)

func TestRuntimeProjectConfigReceiptPreservesInheritedSecretEvidence(t *testing.T) {
	config := &RuntimeProjectConfig{EnvironmentID: "00000000-0000-0000-0000-000000000001", Version: 3}
	for _, tc := range []struct {
		name string
		keys []string
	}{
		{name: "legacy"},
		{name: "confirmed empty", keys: []string{}},
		{name: "inherited", keys: []string{"QUEUE_BATCH_SIZE"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, keys := decodeRuntimeProjectConfig(runtimeProjectConfigJSON(config, tc.keys), "")
			if got == nil || *got != *config || (keys == nil) != (tc.keys == nil) || !slices.Equal(keys, tc.keys) {
				t.Fatalf("decoded receipt = %+v, keys = %#v, want %+v and %#v", got, keys, config, tc.keys)
			}
		})
	}
}
