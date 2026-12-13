package main

import (
	"reflect"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestPlanAppCapabilities(t *testing.T) {
	for _, tc := range []struct {
		name    string
		options *api.ContainerOptions
		uid     uint32
		want    appCapabilityPlan
		lastCap int
	}{
		{"nothing", nil, 1000, appCapabilityPlan{}, 0},
		{"add for a non-root user", &api.ContainerOptions{CapAdd: []string{"NET_ADMIN", "NET_BIND_SERVICE"}}, 1000,
			appCapabilityPlan{Ambient: []int{10, 12}}, 0},
		{"add for root changes nothing", &api.ContainerOptions{CapAdd: []string{"NET_ADMIN"}}, 0, appCapabilityPlan{}, 0},
		{"drop for root", &api.ContainerOptions{CapDrop: []string{"MKNOD", "NET_RAW"}}, 0,
			appCapabilityPlan{Drop: []int{13, 27}}, 0},
		{"drop for a non-root user borrows SETPCAP", &api.ContainerOptions{CapDrop: []string{"MKNOD"}}, 1000,
			appCapabilityPlan{Ambient: []int{8}, Drop: []int{27}, Lower: []int{8}}, 0},
		{"add wins over drop ALL", &api.ContainerOptions{CapAdd: []string{"SETPCAP"}, CapDrop: []string{"ALL"}}, 1000,
			appCapabilityPlan{Ambient: []int{8}, Drop: []int{0, 1, 2, 3, 4, 5, 6, 7, 9, 10}}, 10},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lastCap := tc.lastCap
			if lastCap == 0 {
				lastCap = capLastKnown
			}
			got, err := planAppCapabilities(tc.options, tc.uid, lastCap)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("plan = %+v, want %+v", got, tc.want)
			}
		})
	}
	if _, err := planAppCapabilities(&api.ContainerOptions{CapAdd: []string{"SYS_ADMIN"}}, 1000, 40); err == nil {
		t.Fatal("SYS_ADMIN was granted")
	}
}

func TestCapsHelperArgRoundTrip(t *testing.T) {
	plan := appCapabilityPlan{Ambient: []int{8}, Drop: []int{27}, Lower: []int{8}}
	arg, err := plan.helperArg()
	if err != nil {
		t.Fatal(err)
	}
	limits, err := ulimitHelperArgs(nil, "/usr/bin/app", []string{"app", "serve"})
	if err != nil {
		t.Fatal(err)
	}
	args := append([]string{arg}, limits[1:]...)
	got, rest, ok, err := parseCapsHelperArg(args)
	if err != nil || !ok {
		t.Fatalf("parse: ok=%v err=%v", ok, err)
	}
	if !reflect.DeepEqual(got.Drop, plan.Drop) || !reflect.DeepEqual(got.Lower, plan.Lower) {
		t.Fatalf("plan = %+v", got)
	}
	ulimits, path, argv, err := parseUlimitHelperArgs(rest)
	if err != nil || len(ulimits) != 0 || path != "/usr/bin/app" || !reflect.DeepEqual(argv, []string{"app", "serve"}) {
		t.Fatalf("rest = %v %q %v %v", ulimits, path, argv, err)
	}
	if _, rest, ok, _ := parseCapsHelperArg(limits[1:]); ok || len(rest) != len(limits)-1 {
		t.Fatal("ulimits-only arguments read as capabilities")
	}
	if _, _, _, err := parseCapsHelperArg([]string{`caps={"drop":[99]}`}); err == nil {
		t.Fatal("out-of-range capability accepted")
	}
}

func TestTmpfsMountSize(t *testing.T) {
	for _, tc := range []struct {
		requested int64
		ramMB     int
		want      int64
		lowered   bool
	}{
		{0, 512, 0, false},
		{64 << 20, 512, 64 << 20, false},
		{300 << 20, 512, 256 << 20, true},
		{300 << 20, 0, 300 << 20, false},
	} {
		got, lowered := tmpfsMountSize(tc.requested, tc.ramMB)
		if got != tc.want || lowered != tc.lowered {
			t.Errorf("tmpfsMountSize(%d, %d) = %d, %v; want %d, %v", tc.requested, tc.ramMB, got, lowered, tc.want, tc.lowered)
		}
	}
	if got := tmpfsMountData(0o1777, 1024); got != "mode=1777,size=1024" {
		t.Errorf("tmpfsMountData = %q", got)
	}
	if got := sysctlPath("net.core.somaxconn"); got != "/proc/sys/net/core/somaxconn" {
		t.Errorf("sysctlPath = %q", got)
	}
}

func TestEnvironmentConfigValue(t *testing.T) {
	env := []string{"A=1", "B=first", "B=second"}
	secrets := map[string]string{"C": "secret", "A": "ignored"}
	for _, tc := range []struct {
		name, want string
		ok         bool
	}{{"A", "1", true}, {"B", "second", true}, {"C", "secret", true}, {"D", "", false}} {
		if got, ok := environmentConfigValue(env, secrets, tc.name); got != tc.want || ok != tc.ok {
			t.Errorf("environmentConfigValue(%s) = %q, %v; want %q, %v", tc.name, got, ok, tc.want, tc.ok)
		}
	}
}
