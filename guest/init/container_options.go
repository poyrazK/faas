package main

import (
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// appCapsHelperPrefix marks the optional first argument of the app exec
// helper (appUlimitHelperArg0) that carries the capability changes of a
// Compose service's cap_add and cap_drop (ADR-20261213183620).
const appCapsHelperPrefix = "caps="

// capSetPCap is CAP_SETPCAP, which dropping from the bounding set needs.
const capSetPCap = 8

// capLastKnown is the highest capability number api.Capabilities names.
const capLastKnown = 40

// appCapabilityPlan is how guest-init applies cap_add and cap_drop to the
// main app process.
//
//   - Ambient are raised for a non-root app user before it execs, so they
//     survive execve. Root already holds every capability in its bounding
//     set, so it gets none.
//   - Drop are removed from the bounding set by the exec helper, which then
//     lowers Lower from its ambient set: SETPCAP when it was raised only so
//     the helper could drop.
type appCapabilityPlan struct {
	Ambient []int `json:"-"`
	Drop    []int `json:"drop,omitempty"`
	Lower   []int `json:"lower,omitempty"`
}

// planAppCapabilities resolves options for an app running as uid. cap_add
// wins over cap_drop for the same capability, as with ALL plus a list in
// Docker. lastCap is the guest kernel's highest capability.
func planAppCapabilities(options *api.ContainerOptions, uid uint32, lastCap int) (appCapabilityPlan, error) {
	var plan appCapabilityPlan
	if options == nil || (len(options.CapAdd) == 0 && len(options.CapDrop) == 0) {
		return plan, nil
	}
	added := map[int]bool{}
	for _, name := range options.CapAdd {
		number, ok := api.Capabilities[name]
		if !ok || !api.CapabilityGrantable(name) {
			return plan, fmt.Errorf("cap_add %q cannot be granted", name)
		}
		if number <= lastCap {
			added[number] = true
		}
	}
	dropped := map[int]bool{}
	for _, name := range options.CapDrop {
		if name == "ALL" {
			for number := 0; number <= lastCap; number++ {
				dropped[number] = true
			}
			continue
		}
		number, ok := api.Capabilities[name]
		if !ok {
			return plan, fmt.Errorf("cap_drop %q is not a capability", name)
		}
		if number <= lastCap {
			dropped[number] = true
		}
	}
	for number := range dropped {
		if !added[number] {
			plan.Drop = append(plan.Drop, number)
		}
	}
	slices.Sort(plan.Drop)
	if uid == 0 {
		return plan, nil
	}
	for number := range added {
		plan.Ambient = append(plan.Ambient, number)
	}
	if len(plan.Drop) > 0 && !added[capSetPCap] {
		plan.Ambient = append(plan.Ambient, capSetPCap)
		plan.Lower = []int{capSetPCap}
	}
	slices.Sort(plan.Ambient)
	return plan, nil
}

// needsHelper reports whether the exec helper must run: only it can drop
// bounding capabilities, on the thread that then execs the app.
func (p appCapabilityPlan) needsHelper() bool {
	return len(p.Drop) > 0 || len(p.Lower) > 0
}

// helperArg encodes the helper's part of p as appCapsHelperPrefix+JSON.
func (p appCapabilityPlan) helperArg() (string, error) {
	encoded, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	return appCapsHelperPrefix + string(encoded), nil
}

// parseCapsHelperArg reverses helperArg. ok is false when args does not
// start with one, so a helper started for ulimits alone reads as before.
func parseCapsHelperArg(args []string) (appCapabilityPlan, []string, bool, error) {
	var plan appCapabilityPlan
	if len(args) == 0 || !strings.HasPrefix(args[0], appCapsHelperPrefix) {
		return plan, args, false, nil
	}
	if err := json.Unmarshal([]byte(strings.TrimPrefix(args[0], appCapsHelperPrefix)), &plan); err != nil {
		return plan, nil, true, fmt.Errorf("decode capabilities: %w", err)
	}
	for _, number := range append(slices.Clone(plan.Drop), plan.Lower...) {
		if number < 0 || number > capLastKnown {
			return plan, nil, true, fmt.Errorf("capability %d is out of range", number)
		}
	}
	return plan, args[1:], true, nil
}

// tmpfsMountSize is the size a tmpfs or /dev/shm is mounted with: the
// requested bytes, at most half of ramMB (ADR-20261213183620), or 0 for the
// kernel default, which is that same half. lowered reports a cut.
func tmpfsMountSize(requested int64, ramMB int) (size int64, lowered bool) {
	if requested <= 0 {
		return 0, false
	}
	if ramMB > 0 {
		limit := int64(ramMB) << 19 // half of ramMB MiB, in bytes
		if requested > limit {
			return limit, true
		}
	}
	return requested, false
}

// tmpfsMountData is the tmpfs mount data for one mount.
func tmpfsMountData(mode uint32, size int64) string {
	data := "mode=" + strconv.FormatUint(uint64(mode), 8)
	if size > 0 {
		data += ",size=" + strconv.FormatInt(size, 10)
	}
	return data
}

// sysctlPath is the /proc/sys file of a dotted sysctl name. The api allowlist
// keeps names free of '/' and '..'.
func sysctlPath(name string) string {
	return path.Join("/proc/sys", strings.ReplaceAll(name, ".", "/"))
}

// environmentConfigValue returns the value an environment-backed Compose
// config reads (ADR-20261213183620): the app's variable, last one winning as
// in exec, else the app secret of that name.
func environmentConfigValue(env []string, secrets map[string]string, name string) (string, bool) {
	value, found := "", false
	for _, entry := range env {
		if key, v, ok := strings.Cut(entry, "="); ok && key == name {
			value, found = v, true
		}
	}
	if found {
		return value, true
	}
	value, found = secrets[name]
	return value, found
}
