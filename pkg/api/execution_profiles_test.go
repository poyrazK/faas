package api

import "testing"

func TestExecutionProfilesAdmissionAndSnapshotShape(t *testing.T) {
	for _, tc := range []struct {
		profile ExecutionProfile
		runtime ExecutionRuntime
		valid   bool
	}{
		{"", ExecutionRuntimeNode24, true}, {ExecutionProfileStandard, ExecutionRuntimePython313, true},
		{ExecutionProfilePythonDataV1, ExecutionRuntimePython313, true}, {ExecutionProfilePythonDataV1, ExecutionRuntimeNode24, false},
		{ExecutionProfilePythonDataV1, ExecutionRuntimePython312, false}, {"custom-packages", ExecutionRuntimePython313, false},
	} {
		request := CreateExecutionRequest{Runtime: tc.runtime, Profile: tc.profile, Source: "def main(input, context): return input"}
		resolved, problem := request.Resolve(PlanPro)
		if (problem == nil) != tc.valid {
			t.Fatalf("profile=%s/runtime=%s: %v", tc.profile, tc.runtime, problem)
		}
		if !tc.valid {
			continue
		}
		if resolved.Profile != tc.profile.Normalized() {
			t.Fatal("profile not resolved")
		}
		if tc.profile.Normalized() == ExecutionProfilePythonDataV1 && resolved.SnapshotShape().Profile != ExecutionProfilePythonDataV1 {
			t.Fatal("profile omitted from snapshot shape")
		}
	}
}

func TestPythonDataProfileDefaultsLeaveRoomForItsImports(t *testing.T) {
	resolve := func(plan Plan, profile ExecutionProfile, limits *ExecutionLimitRequest) ResolvedExecutionLimits {
		t.Helper()
		request := CreateExecutionRequest{Runtime: ExecutionRuntimePython313, Profile: profile, Source: "def main(input, context): return input", Limits: limits}
		resolved, problem := request.Resolve(plan)
		if problem != nil {
			t.Fatalf("%s/%s: %v", plan, profile, problem)
		}
		return resolved.Limits
	}
	for _, tc := range []struct {
		name               string
		plan               Plan
		profile            ExecutionProfile
		limits             *ExecutionLimitRequest
		timeoutMS, cpuMill int
	}{
		{"pro_defaults", PlanPro, ExecutionProfilePythonDataV1, nil, 15_000, 1000},
		{"hobby_is_capped_by_its_plan", PlanHobby, ExecutionProfilePythonDataV1, nil, 10_000, 1000},
		{"explicit_limits_win", PlanPro, ExecutionProfilePythonDataV1, &ExecutionLimitRequest{TimeoutMS: 7000, CPUMillicores: 500}, 7000, 500},
		{"extended_class_keeps_its_default", PlanPro, ExecutionProfilePythonDataV1, &ExecutionLimitRequest{Class: ExecutionClassExtended}, ExecutionExtendedTimeoutMaxMS, 1000},
		{"standard_unchanged", PlanPro, ExecutionProfileStandard, nil, ExecutionTimeoutDefaultMS, ExecutionCPUMillicoresDefault},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := resolve(tc.plan, tc.profile, tc.limits)
			if got.TimeoutMS != tc.timeoutMS || got.CPUMillicores != tc.cpuMill {
				t.Fatalf("timeout=%d cpu=%d", got.TimeoutMS, got.CPUMillicores)
			}
		})
	}
}
