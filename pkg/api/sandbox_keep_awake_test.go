package api

import "testing"

func TestSandboxSpendMillis(t *testing.T) {
	for _, ram := range []int{256, 2048, 8192} {
		rate := SandboxHourMillicentsMax(ram)
		for _, cents := range []int64{1, 100, SandboxKeepAwakeSpendMaxCents} {
			ms := SandboxSpendMillis(cents, rate)
			// The bill for that time at the memory cap stays within the limit.
			billed := OverageMillicentsForBillableMBSeconds(int64(AppVMMemoryMaxMB(ram)+PerVMOverheadMB) * ms / 1000)
			if ms <= 0 || billed > cents*MillicentsPerCent || billed < cents*MillicentsPerCent*99/100 {
				t.Errorf("%d MB, %d cents: %d ms billed %d millicents", ram, cents, ms, billed)
			}
		}
	}
	if SandboxSpendMillis(100, 0) != 0 || SandboxSpendMillis(0, 5) != 0 {
		t.Error("an unknown rate or no limit pays for time")
	}
}

func TestSandboxKeepAwakeValidate(t *testing.T) {
	for _, tc := range []struct {
		k  *SandboxKeepAwake
		ok bool
	}{
		{nil, true},
		{&SandboxKeepAwake{SpendLimitCents: 1}, true},
		{&SandboxKeepAwake{SpendLimitCents: SandboxKeepAwakeSpendMaxCents, QuietMillis: 300_000}, true},
		{&SandboxKeepAwake{}, false},
		{&SandboxKeepAwake{SpendLimitCents: SandboxKeepAwakeSpendMaxCents + 1}, false},
		{&SandboxKeepAwake{SpendLimitCents: 1, QuietMillis: -1}, false},
	} {
		if prob := tc.k.Validate(); (prob == nil) != tc.ok {
			t.Errorf("%+v: %v", tc.k, prob)
		}
	}
}

func TestSandboxKeepAwakeMaxSec(t *testing.T) {
	if got := SandboxKeepAwakeMaxSec(PlanHobby, SandboxKindPersistent); got != 86_400 {
		t.Errorf("persistent = %d", got)
	}
	if got := SandboxKeepAwakeMaxSec(PlanFree, SandboxKindEphemeral); got != 1800 {
		t.Errorf("ephemeral = %d", got)
	}
}
