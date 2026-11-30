package api

import "testing"

func TestSmallestPlanForAppLayer(t *testing.T) {
	capOf := func(p Plan) int {
		l, _ := LimitsFor(p)
		return l.EphemeralDiskMaxMB()
	}
	tests := []struct {
		name       string
		requiredMB int
		content    int64
		fullRootfs bool
		want       Plan
	}{
		{"fits free", capOf(PlanFree), 0, false, PlanFree},
		{"one over free", capOf(PlanFree) + 1, 0, false, PlanHobby},
		{"over hobby", capOf(PlanHobby) + 1, 0, false, PlanPro},
		{"over pro", capOf(PlanPro) + 1, 0, false, PlanScale},
		{"over every plan", capOf(PlanScale) + 1, 0, false, ""},
		// Hobby's full-rootfs ceiling equals Free's, so a full-rootfs layer
		// over it needs Pro even when Hobby's filesystem would hold it.
		{"full rootfs over hobby ceiling", capOf(PlanFree) + 1, MaxFullRootfsLayerBytes[PlanHobby] + 1, true, PlanPro},
		{"two-drive ignores the full-rootfs ceiling", capOf(PlanFree) + 1, MaxFullRootfsLayerBytes[PlanHobby] + 1, false, PlanHobby},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, capMB, ok := SmallestPlanForAppLayer(tt.requiredMB, tt.content, tt.fullRootfs)
			if got != tt.want || ok != (tt.want != "") {
				t.Fatalf("plan = %q ok=%v, want %q", got, ok, tt.want)
			}
			if ok && capMB != capOf(got) {
				t.Fatalf("cap = %d, want %d", capMB, capOf(got))
			}
		})
	}
}
