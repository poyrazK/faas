package main

import (
	"encoding/json"
	"testing"

	"github.com/onebox-faas/faas/pkg/runtimeconfig"
)

type recordingDiskFloor struct{ gb []int }

func (r *recordingDiskFloor) SetSandboxMinFreeDiskGB(gb int) error {
	r.gb = append(r.gb, gb)
	return nil
}

func TestApplySandboxDiskFloorReadsOnlyItsKey(t *testing.T) {
	var floor recordingDiskFloor
	if err := applySandboxDiskFloor(&floor, runtimeconfig.KeySandboxNodeMinFreeDiskGB, json.RawMessage("80")); err != nil {
		t.Fatal(err)
	}
	if err := applySandboxDiskFloor(&floor, runtimeconfig.KeyBuilderSlots, json.RawMessage("3")); err != nil {
		t.Fatal(err)
	}
	if err := applySandboxDiskFloor(&floor, runtimeconfig.KeySandboxNodeMinFreeDiskGB, json.RawMessage(`"lots"`)); err == nil {
		t.Fatal("a non-integer floor was applied")
	}
	if len(floor.gb) != 1 || floor.gb[0] != 80 {
		t.Fatalf("applied floors = %v, want [80]", floor.gb)
	}
}
