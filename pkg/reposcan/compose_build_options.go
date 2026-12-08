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
// shm_size, ulimits and labels into options. Values the builder cannot apply
// are left out with a warning; malformed values are errors.
func composeBuildTimeOptions(declared map[string]any, options *api.DockerfileBuildOptions) ([]string, error) {
	var warnings []string
	cacheFrom, cacheWarnings, err := composeBuildCacheFrom(declared["cache_from"])
	if err != nil {
		return nil, err
	}
	warnings = append(warnings, cacheWarnings...)
	options.CacheFrom = cacheFrom
	network, networkWarning, err := composeBuildNetwork(declared["network"])
	if err != nil {
		return nil, err
	}
	if networkWarning != "" {
		warnings = append(warnings, networkWarning)
	}
	options.Network = network
	hosts, hostWarnings, err := composeExtraHosts(declared["extra_hosts"])
	if err != nil {
		return nil, fmt.Errorf("build.%w", err)
	}
	for _, warning := range hostWarnings {
		warnings = append(warnings, "build."+warning)
	}
	options.ExtraHosts = hosts
	if raw := declared["shm_size"]; raw != nil {
		mb, err := composeMemoryMB(raw)
		if err != nil {
			return nil, fmt.Errorf("build.shm_size: %w", err)
		}
		options.ShmSizeMB = mb
	}
	if options.Ulimits, err = composeBuildUlimits(declared["ulimits"]); err != nil {
		return nil, err
	}
	if options.Labels, err = composeBuildLabels(declared["labels"]); err != nil {
		return nil, err
	}
	return warnings, nil
}

// composeBuildCacheFrom keeps registry caches: a plain image reference or
// type=registry,ref=<image>. Other cache types are left out with a warning.
func composeBuildCacheFrom(raw any) ([]string, []string, error) {
	var items []any
	switch typed := raw.(type) {
	case nil:
		return nil, nil, nil
	case string:
		items = []any{typed}
	case []any:
		items = typed
	default:
		return nil, nil, fmt.Errorf("build.cache_from must be a list of image references")
	}
	var refs, warnings []string
	for _, item := range items {
		text, ok := item.(string)
		if !ok {
			return nil, nil, fmt.Errorf("build.cache_from entries must be image references")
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
			return nil, nil, err
		}
		if !slices.Contains(refs, ref) {
			refs = append(refs, ref)
		}
	}
	return refs, warnings, nil
}

// composeBuildNetwork honors "none". The default network needs nothing;
// host and named networks are left out with a warning.
func composeBuildNetwork(raw any) (string, string, error) {
	if raw == nil {
		return "", "", nil
	}
	name, ok := raw.(string)
	if !ok {
		return "", "", fmt.Errorf("build.network must be a string")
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

// composeBuildUlimits reads the mapping of name to one limit (soft and hard)
// or to {soft, hard}, sorted by name.
func composeBuildUlimits(raw any) ([]api.DockerfileBuildUlimit, error) {
	if raw == nil {
		return nil, nil
	}
	declared, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("build.ulimits must be a mapping")
	}
	limits := make([]api.DockerfileBuildUlimit, 0, len(declared))
	for _, name := range slices.Sorted(maps.Keys(declared)) {
		limit := api.DockerfileBuildUlimit{Name: name}
		switch value := declared[name].(type) {
		case map[string]any:
			soft, softOK := composeUlimitValue(value["soft"])
			hard, hardOK := composeUlimitValue(value["hard"])
			if !softOK || !hardOK {
				return nil, fmt.Errorf("build.ulimits.%s must set soft and hard as numbers", name)
			}
			limit.Soft, limit.Hard = soft, hard
		default:
			n, ok := composeUlimitValue(value)
			if !ok {
				return nil, fmt.Errorf("build.ulimits.%s must be a number or {soft, hard}", name)
			}
			limit.Soft, limit.Hard = n, n
		}
		limits = append(limits, limit)
	}
	return limits, nil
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
				return nil, fmt.Errorf("build.labels.%s must be a string, number or boolean", key)
			}
			labels[key] = text
		}
	case []any:
		for _, item := range typed {
			entry, ok := item.(string)
			if !ok {
				return nil, fmt.Errorf("build.labels list entries must be key=value")
			}
			key, value, _ := strings.Cut(entry, "=")
			labels[key] = value
		}
	default:
		return nil, fmt.Errorf("build.labels must be a mapping or a list")
	}
	if len(labels) == 0 {
		return nil, nil
	}
	return labels, nil
}
