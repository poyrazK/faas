package sandboxproto

import "testing"

func TestGrowWorkspaceIsAHostOnlyOpWithoutArguments(t *testing.T) {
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
