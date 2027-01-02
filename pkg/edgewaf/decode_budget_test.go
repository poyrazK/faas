package edgewaf

import (
	"testing"
	"time"
)

// ADR-20261202210153 amendment 10: a body decode is charged to the budget
// of the check that asked for it; once that budget is spent, the next
// decode is refused. The two budgets are apart.
func TestDecodeBudgets(t *testing.T) {
	i, _ := newClockedInspector(&recordingObserver{})
	const app, client = "app-1", "203.0.113.7"

	ok, charge := i.AdmitInlineDecode(app, "")
	if !ok || charge == nil {
		t.Fatal("fresh inline budget refused a decode")
	}
	charge(time.Hour) // far past any burst
	if ok, _ := i.AdmitInlineDecode(app, ""); ok {
		t.Error("inline decode admitted after the budget was spent")
	}
	if ok, _ := i.AdmitEmergencyDecode(app, client); !ok {
		t.Fatal("a spent inline budget refused an emergency decode")
	}

	ok, charge = i.AdmitEmergencyDecode(app, client)
	if !ok || charge == nil {
		t.Fatal("fresh emergency budget refused a decode")
	}
	charge(time.Hour)
	// The client's network share is spent: its next decode is refused,
	// whatever the spare holds.
	if ok, _ := i.AdmitEmergencyDecode(app, client); ok {
		t.Error("emergency decode admitted after the network's share was spent")
	}
	if ok, _ := i.AdmitInlineDecode("app-2", ""); !ok {
		t.Error("another app's inline budget was spent")
	}
}
