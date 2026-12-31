package main

import (
	"encoding/json"
	"testing"

	"github.com/onebox-faas/faas/pkg/runtimeconfig"
)

type recordingDiskFloor struct{ gb, budget []int }

func (r *recordingDiskFloor) SetSandboxMinFreeDiskGB(gb int) error {
	r.gb = append(r.gb, gb)
	return nil
}

func (r *recordingDiskFloor) SetNodeBudgetGB(gb int) error {
	r.budget = append(r.budget, gb)
	return nil
}

func TestApplySandboxDiskReadsOnlyItsKeys(t *testing.T) {
	var floor recordingDiskFloor
	if err := applySandboxDisk(&floor, &floor, runtimeconfig.KeySandboxNodeMinFreeDiskGB, json.RawMessage("80")); err != nil {
		t.Fatal(err)
	}
	if err := applySandboxDisk(&floor, &floor, runtimeconfig.KeyBuilderSlots, json.RawMessage("3")); err != nil {
		t.Fatal(err)
	}
	if err := applySandboxDisk(&floor, &floor, runtimeconfig.KeySandboxNodeMinFreeDiskGB, json.RawMessage(`"lots"`)); err == nil {
		t.Fatal("a non-integer floor was applied")
	}
	if err := applySandboxDisk(&floor, &floor, runtimeconfig.KeySandboxVolumeNodeBudgetGB, json.RawMessage("100")); err != nil {
		t.Fatal(err)
	}
	if len(floor.budget) != 1 || floor.budget[0] != 100 {
		t.Fatalf("applied budgets = %v, want [100]", floor.budget)
	}
	if len(floor.gb) != 1 || floor.gb[0] != 80 {
		t.Fatalf("applied floors = %v, want [80]", floor.gb)
	}
}
