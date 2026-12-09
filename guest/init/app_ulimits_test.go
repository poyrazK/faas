package main

import (
	"reflect"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// ADR-20261208170000: Compose ulimits resolve to Linux resources and travel
// through the exec helper's argv unchanged.
func TestResolveUlimits(t *testing.T) {
	got, err := resolveUlimits([]api.Ulimit{{Name: "memlock", Soft: -1, Hard: -1}, {Name: "nofile", Soft: 1024, Hard: 65536}})
	if err != nil {
		t.Fatal(err)
	}
	want := []rlimitSetting{
		{name: "memlock", resource: 8, soft: rlimitInfinity, hard: rlimitInfinity},
		{name: "nofile", resource: 7, soft: 1024, hard: 65536},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("resolveUlimits = %+v, want %+v", got, want)
	}
	if _, err := resolveUlimits([]api.Ulimit{{Name: "as", Soft: 1, Hard: 1}}); err == nil {
		t.Fatal("unknown name resolved")
	}
	for _, name := range []string{"core", "cpu", "data", "fsize", "locks", "memlock", "msgqueue", "nice", "nofile", "nproc", "rss", "rtprio", "rttime", "sigpending", "stack"} {
		if !api.UlimitName(name) {
			t.Fatalf("%s is not an api ulimit name", name)
		}
		if _, ok := ulimitResources[name]; !ok {
			t.Fatalf("%s has no Linux resource", name)
		}
	}
}

func TestUlimitHelperArgsRoundTrip(t *testing.T) {
	limits := []api.Ulimit{{Name: "nproc", Soft: 10, Hard: 20}}
	args, err := ulimitHelperArgs(limits, "/usr/bin/java", []string{"java", "-jar", "app.jar"})
	if err != nil {
		t.Fatal(err)
	}
	if args[0] != appUlimitHelperArg0 {
		t.Fatalf("argv0 = %q", args[0])
	}
	gotLimits, path, argv, err := parseUlimitHelperArgs(args[1:])
	if err != nil || path != "/usr/bin/java" || !reflect.DeepEqual(argv, []string{"java", "-jar", "app.jar"}) || !reflect.DeepEqual(gotLimits, limits) {
		t.Fatalf("round trip = %+v %q %q %v", gotLimits, path, argv, err)
	}
	if _, _, _, err := parseUlimitHelperArgs([]string{"[]"}); err == nil {
		t.Fatal("short argv parsed")
	}
}
