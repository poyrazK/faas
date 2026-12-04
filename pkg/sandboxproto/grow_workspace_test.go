package sandboxproto

import "testing"

func TestGrowWorkspaceIsAHostOnlyOp(t *testing.T) {
	if err := (Request{Op: OpGrowWorkspace}).Validate(); err != nil {
		t.Fatalf("grow_workspace refused: %v", err)
	}
	if !IsHostOnly(OpGrowWorkspace) {
		t.Fatal("grow_workspace is open to callers; only vmmd may send it")
	}
	if IsHostOnly(OpExec) {
		t.Fatal("exec became host-only")
	}
}

func TestGrowWorkspaceTakesTheDriveSize(t *testing.T) {
	if err := (Request{Op: OpGrowWorkspace, DeviceBytes: 4 << 30}).Validate(); err != nil {
		t.Fatalf("grow_workspace with a drive size refused: %v", err)
	}
	if err := (Request{Op: OpGrowWorkspace, DeviceBytes: -1}).Validate(); err == nil {
		t.Fatal("a negative drive size was accepted")
	}
}
