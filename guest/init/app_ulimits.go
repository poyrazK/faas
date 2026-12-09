package main

import (
	"encoding/json"
	"fmt"

	"github.com/onebox-faas/faas/pkg/api"
)

// appUlimitHelperArg0 is the argv[0] of the re-executed guest-init that sets
// a Compose service's ulimits (ADR-20261208170000) on itself and then execs
// the app, so the app's first instruction already runs under them.
const appUlimitHelperArg0 = "guest-init-ulimit-exec"

// rlimitInfinity is RLIM_INFINITY, what -1 (unlimited) becomes.
const rlimitInfinity = ^uint64(0)

// ulimitResources maps Docker's ulimit names to Linux RLIMIT_* numbers
// (asm-generic/resource.h; x86_64 uses the generic values).
var ulimitResources = map[string]int{
	"cpu": 0, "fsize": 1, "data": 2, "stack": 3, "core": 4, "rss": 5,
	"nproc": 6, "nofile": 7, "memlock": 8, "locks": 10, "sigpending": 11,
	"msgqueue": 12, "nice": 13, "rtprio": 14, "rttime": 15,
}

// rlimitSetting is one resolved ulimit.
type rlimitSetting struct {
	name     string
	resource int
	soft     uint64
	hard     uint64
}

// resolveUlimits validates limits and turns them into setrlimit arguments.
func resolveUlimits(limits []api.Ulimit) ([]rlimitSetting, error) {
	if err := api.ValidateUlimits("ulimits", limits); err != nil {
		return nil, err
	}
	out := make([]rlimitSetting, 0, len(limits))
	for _, limit := range limits {
		resource, ok := ulimitResources[limit.Name]
		if !ok {
			return nil, fmt.Errorf("ulimits %q has no Linux resource", limit.Name)
		}
		out = append(out, rlimitSetting{name: limit.Name, resource: resource, soft: rlimitValue(limit.Soft), hard: rlimitValue(limit.Hard)})
	}
	return out, nil
}

func rlimitValue(v int64) uint64 {
	if v == -1 {
		return rlimitInfinity
	}
	return uint64(v)
}

// ulimitHelperArgs is the helper's argv: its name, the encoded limits, the
// app's resolved path and the app's own argv.
func ulimitHelperArgs(limits []api.Ulimit, path string, argv []string) ([]string, error) {
	encoded, err := json.Marshal(limits)
	if err != nil {
		return nil, err
	}
	return append([]string{appUlimitHelperArg0, string(encoded), path}, argv...), nil
}

// parseUlimitHelperArgs reverses ulimitHelperArgs (without argv[0]).
func parseUlimitHelperArgs(args []string) ([]api.Ulimit, string, []string, error) {
	if len(args) < 3 {
		return nil, "", nil, fmt.Errorf("want limits, path and argv")
	}
	var limits []api.Ulimit
	if err := json.Unmarshal([]byte(args[0]), &limits); err != nil {
		return nil, "", nil, fmt.Errorf("decode limits: %w", err)
	}
	return limits, args[1], args[2:], nil
}
