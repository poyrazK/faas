// adr: 20261027090013

package apidserver_test

import (
	"encoding/json"
	"strconv"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/runtimeconfig"
)

func TestRuntimeConfigSandboxNodeDiskFloor(t *testing.T) {
	m := apidserver.NewRuntimeConfigManager(func(string) string { return "" })
	key := runtimeconfig.KeySandboxNodeMinFreeDiskGB
	def, ok := m.Definition(key)
	if !ok || !def.Mutable {
		t.Fatalf("%s: defined %v, mutable %v; want a mutable entry", key, ok, def.Mutable)
	}
	if string(def.Default) != strconv.Itoa(api.SandboxNodeMinFreeDiskGBDefault) {
		t.Fatalf("%s default = %s, want %d", key, def.Default, api.SandboxNodeMinFreeDiskGBDefault)
	}
	for _, c := range []struct {
		value string
		ok    bool
	}{
		{"0", true},
		{"80", true},
		{strconv.Itoa(api.SandboxNodeMinFreeDiskGBMax), true},
		{strconv.Itoa(api.SandboxNodeMinFreeDiskGBMax + 1), false},
		{"-1", false},
		{`"50"`, false},
	} {
		if err := m.Apply(key, json.RawMessage(c.value)); (err == nil) != c.ok {
			t.Fatalf("%s = %s: err %v, want ok %v", key, c.value, err, c.ok)
		}
	}
}

// adr: 20261230101742
func TestRuntimeConfigSandboxVolumeNodeBudget(t *testing.T) {
	m := apidserver.NewRuntimeConfigManager(func(string) string { return "" })
	key := runtimeconfig.KeySandboxVolumeNodeBudgetGB
	def, ok := m.Definition(key)
	if !ok || !def.Mutable || string(def.Default) != strconv.Itoa(api.SandboxVolumeNodeBudgetGBDefault) {
		t.Fatalf("%s: defined %v, mutable %v, default %s", key, ok, def.Mutable, def.Default)
	}
	least := api.LargestSandboxVolumeSessionGB()
	for value, valid := range map[string]bool{
		"0": true, strconv.Itoa(least): true, strconv.Itoa(least - 1): false, "-1": false, `"80"`: false,
		strconv.Itoa(api.SandboxVolumeNodeBudgetGBMax): true, strconv.Itoa(api.SandboxVolumeNodeBudgetGBMax + 1): false,
	} {
		if err := m.Apply(key, json.RawMessage(value)); (err == nil) != valid {
			t.Errorf("%s = %s: err %v, want valid %v", key, value, err, valid)
		}
	}
}
