package reposcan

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// composeBuildTimeKeys are the build keys composeBuildTimeOptions reads
// (ADR-20261208130000).
var composeBuildTimeKeys = []string{"cache_from", "network", "extra_hosts", "shm_size", "ulimits", "labels"}

// composeBuildTimeOptions reads build.cache_from, network, extra_hosts,
// shm_size, ulimits and labels into options. The scan used to ignore these
// keys with a warning, so a value the builder cannot apply, malformed or over
// a limit, is still only a warning and is left out; it never fails the scan.
func composeBuildTimeOptions(declared map[string]any, options *api.DockerfileBuildOptions) []string {
	var warnings []string
	leaveOut := func(key string, err error) {
		warnings = append(warnings, fmt.Sprintf("build.%s ignored: %v", key, err))
	}
	cacheFrom, cacheWarnings := composeBuildCacheFrom(declared["cache_from"])
	warnings = append(warnings, cacheWarnings...)
	options.CacheFrom = cacheFrom
	if network, warning, err := composeBuildNetwork(declared["network"]); err != nil {
		leaveOut("network", err)
	} else {
		if warning != "" {
			warnings = append(warnings, warning)
		}
		options.Network = network
	}
	if hosts, hostWarnings, err := composeExtraHosts(declared["extra_hosts"]); err != nil {
		leaveOut("extra_hosts", err)
	} else if err := (&api.DockerfileBuildOptions{ExtraHosts: hosts}).Validate(); err != nil {
		leaveOut("extra_hosts", err)
	} else {
		for _, warning := range hostWarnings {
			// The service key's advice (depends_on) does not apply to a build.
			if head, _, ok := strings.Cut(warning, " left out:"); ok {
				warning = head + " left out: a build has no host machine to reach"
			}
			warnings = append(warnings, "build."+warning)
		}
		options.ExtraHosts = hosts
	}
	if raw := declared["shm_size"]; raw != nil {
		if mb, err := composeMemoryMB(raw); err != nil {
			leaveOut("shm_size", err)
		} else if err := (&api.DockerfileBuildOptions{ShmSizeMB: mb}).Validate(); err != nil {
			leaveOut("shm_size", err)
		} else {
			options.ShmSizeMB = mb
		}
	}
	if ulimits, err := composeUlimits(declared["ulimits"]); err != nil {
		leaveOut("ulimits", err)
	} else if err := (&api.DockerfileBuildOptions{Ulimits: ulimits}).Validate(); err != nil {
		leaveOut("ulimits", err)
	} else {
		options.Ulimits = ulimits
	}
	if labels, err := composeBuildLabels(declared["labels"]); err != nil {
		leaveOut("labels", err)
	} else if err := (&api.DockerfileBuildOptions{Labels: labels}).Validate(); err != nil {
		leaveOut("labels", err)
	} else {
		options.Labels = labels
	}
	return warnings
}

// composeBuildCacheFrom keeps registry caches: a plain image reference or
// type=registry,ref=<image>. Other cache types, malformed references and
// entries over DockerfileBuildCacheFromMax are left out with a warning.
func composeBuildCacheFrom(raw any) ([]string, []string) {
	var items []any
	switch typed := raw.(type) {
	case nil:
		return nil, nil
	case string:
		items = []any{typed}
	case []any:
		items = typed
	default:
		return nil, []string{"build.cache_from ignored: it must be a list of image references"}
	}
	var refs, warnings []string
	for _, item := range items {
		text, ok := item.(string)
		if !ok {
			warnings = append(warnings, fmt.Sprintf("build.cache_from entry %v ignored: it must be an image reference", item))
			continue
		}
		text = strings.TrimSpace(text)
		ref := text
		if strings.Contains(text, "=") {
			attrs := map[string]string{}
			for field := range strings.SplitSeq(text, ",") {
				key, value, _ := strings.Cut(field, "=")
				attrs[strings.TrimSpace(key)] = strings.TrimSpace(value)
			}
			if kind := attrs["type"]; kind != "" && kind != "registry" {
				warnings = append(warnings, fmt.Sprintf("build.cache_from %s ignored: only registry caches are imported", text))
				continue
			}
			ref = attrs["ref"]
		}
		if err := api.ValidateDockerfileBuildCacheRef(ref); err != nil {
			warnings = append(warnings, fmt.Sprintf("build.cache_from %s ignored: %v", text, err))
			continue
		}
		if slices.Contains(refs, ref) {
			continue
		}
		if len(refs) == api.DockerfileBuildCacheFromMax {
			warnings = append(warnings, fmt.Sprintf("build.cache_from %s ignored: at most %d cache images are imported", text, api.DockerfileBuildCacheFromMax))
			continue
		}
		refs = append(refs, ref)
	}
	return refs, warnings
}

// composeBuildNetwork honors "none". The default network needs nothing;
// host and named networks are left out with a warning.
func composeBuildNetwork(raw any) (string, string, error) {
	if raw == nil {
		return "", "", nil
	}
	name, ok := raw.(string)
	if !ok {
		return "", "", fmt.Errorf("it must be a string")
	}
	switch name = strings.TrimSpace(name); name {
	case "", "default", "sandbox":
		return "", "", nil
	case api.DockerfileBuildNetworkNone:
		return api.DockerfileBuildNetworkNone, "", nil
	case "host":
		return "", "build.network host ignored: builds stay in their own sandbox network", nil
	default:
		return "", fmt.Sprintf("build.network %s ignored: Compose networks do not exist during a build", name), nil
	}
}

// composeUlimits reads the mapping of name to one limit (soft and hard)
// or to {soft, hard}, sorted by name.
func composeUlimits(raw any) ([]api.DockerfileBuildUlimit, error) {
	if raw == nil {
		return nil, nil
	}
	declared, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("it must be a mapping")
	}
	limits := make([]api.DockerfileBuildUlimit, 0, len(declared))
	for _, name := range slices.Sorted(maps.Keys(declared)) {
		limit := api.DockerfileBuildUlimit{Name: name}
		switch value := declared[name].(type) {
		case map[string]any:
			soft, softOK := composeUlimitValue(value["soft"])
			hard, hardOK := composeUlimitValue(value["hard"])
			if !softOK || !hardOK {
				return nil, fmt.Errorf("%s must set soft and hard as numbers", name)
			}
			limit.Soft, limit.Hard = soft, hard
		default:
			n, ok := composeUlimitValue(value)
			if !ok {
				return nil, fmt.Errorf("%s must be a number or {soft, hard}", name)
			}
			limit.Soft, limit.Hard = n, n
		}
		limits = append(limits, limit)
	}
	if len(limits) == 0 {
		return nil, nil
	}
	return limits, nil
}

// composeServiceUlimits reads a service's ulimits (ADR-20261208170000). The
// scan used to ignore the key with a warning, so a value the guest cannot
// set is still only a warning and is left out.
func composeServiceUlimits(raw any) ([]api.Ulimit, string) {
	ulimits, err := composeUlimits(raw)
	if err == nil {
		err = api.ValidateUlimits("ulimits", ulimits)
	}
	if err != nil {
		return nil, fmt.Sprintf("ulimits ignored: %v", err)
	}
	return ulimits, ""
}

func composeUlimitValue(raw any) (int64, bool) {
	switch value := raw.(type) {
	case int:
		return int64(value), true
	case int64:
		return value, true
	case uint64:
		if value > 1<<62 {
			return 0, false
		}
		return int64(value), true
	case string:
		n, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
		return n, err == nil
	}
	return 0, false
}

// composeBuildLabels reads the mapping form or the list of "key=value".
func composeBuildLabels(raw any) (map[string]string, error) {
	labels := map[string]string{}
	switch typed := raw.(type) {
	case nil:
		return nil, nil
	case map[string]any:
		for key, value := range typed {
			if value == nil {
				labels[key] = ""
				continue
			}
			text, ok := composeScalarString(value)
			if !ok {
				return nil, fmt.Errorf("%s must be a string, number or boolean", key)
			}
			labels[key] = text
		}
	case []any:
		for _, item := range typed {
			entry, ok := item.(string)
			if !ok {
				return nil, fmt.Errorf("list entries must be key=value")
			}
			key, value, _ := strings.Cut(entry, "=")
			labels[key] = value
		}
	default:
		return nil, fmt.Errorf("it must be a mapping or a list")
	}
	if len(labels) == 0 {
		return nil, nil
	}
	return labels, nil
}
