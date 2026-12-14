package reposcan

import (
	"fmt"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// composeContainerOptions reads a service's sysctls, cap_add, cap_drop,
// shm_size, tmpfs and tmpfs-type volumes (ADR-20261213183620). The scan used
// to ignore these keys with a warning, so a value the guest cannot apply is
// still only a warning and is left out; it never fails the scan.
func composeContainerOptions(s composeCandidate) (*api.ContainerOptions, []string) {
	var warnings []string
	options := &api.ContainerOptions{}
	sysctls, sysctlWarnings := composeSysctls(s.Sysctls)
	options.Sysctls, warnings = sysctls, append(warnings, sysctlWarnings...)
	capAdd, capAddWarnings := composeCapabilities("cap_add", s.CapAdd)
	options.CapAdd, warnings = capAdd, append(warnings, capAddWarnings...)
	capDrop, capDropWarnings := composeCapabilities("cap_drop", s.CapDrop)
	options.CapDrop, warnings = capDrop, append(warnings, capDropWarnings...)
	if s.ShmSize != nil {
		if mb, err := composeMemoryMB(s.ShmSize); err != nil {
			warnings = append(warnings, fmt.Sprintf("shm_size ignored: %v", err))
		} else {
			options.ShmSizeBytes = int64(mb) << 20
		}
	}
	tmpfs, tmpfsWarnings := composeTmpfsMounts(s.Tmpfs, s.Volumes)
	options.Tmpfs, warnings = tmpfs, append(warnings, tmpfsWarnings...)
	if err := api.ValidateContainerOptions(options); err != nil {
		// The readers above keep every part valid; this guards a limit
		// added to the validator but not to them.
		return nil, append(warnings, fmt.Sprintf("sysctls, capabilities, shm_size and tmpfs ignored: %v", err))
	}
	return options.Clone(), warnings
}

// composeSysctls reads the mapping form or a list of "name=value". Docker
// also accepts '/' between the parts of a name.
func composeSysctls(raw any) ([]api.Sysctl, []string) {
	if raw == nil {
		return nil, nil
	}
	values := map[string]string{}
	switch typed := raw.(type) {
	case map[string]any:
		for name, value := range typed {
			values[name] = composeText(value)
		}
	case []any:
		for _, entry := range typed {
			name, value, ok := strings.Cut(composeText(entry), "=")
			if !ok {
				return nil, []string{fmt.Sprintf("sysctls ignored: %q must be name=value", composeText(entry))}
			}
			values[name] = value
		}
	default:
		return nil, []string{"sysctls ignored: must be a mapping or a list of name=value"}
	}
	cleaned := map[string]string{}
	for name, value := range values {
		cleaned[strings.ReplaceAll(strings.TrimSpace(name), "/", ".")] = strings.TrimSpace(value)
	}
	var out []api.Sysctl
	var warnings []string
	for _, name := range slices.Sorted(maps.Keys(cleaned)) {
		candidate := api.Sysctl{Name: name, Value: cleaned[name]}
		if !api.SysctlAllowed(name) {
			warnings = append(warnings, fmt.Sprintf("sysctl %s ignored: only net.*, fs.mqueue.*, the kernel IPC keys, vm.overcommit_memory and vm.max_map_count can be set; the rest steer the guest kernel the platform relies on", name))
			continue
		}
		if err := api.ValidateContainerOptions(&api.ContainerOptions{Sysctls: []api.Sysctl{candidate}}); err != nil {
			warnings = append(warnings, fmt.Sprintf("sysctl %s ignored: %v", name, err))
			continue
		}
		if len(out) == api.ComposeSysctlsMax {
			warnings = append(warnings, fmt.Sprintf("sysctl %s ignored: a service sets at most %d sysctls", name, api.ComposeSysctlsMax))
			continue
		}
		out = append(out, candidate)
	}
	return out, warnings
}

// composeCapabilities reads cap_add or cap_drop: Docker's names, with or
// without CAP_. cap_add keeps only what may be granted; cap_drop keeps known
// names, and ALL alone.
func composeCapabilities(key string, raw any) ([]string, []string) {
	if raw == nil {
		return nil, nil
	}
	entries, ok := raw.([]any)
	if !ok {
		return nil, []string{fmt.Sprintf("%s ignored: must be a list of capability names", key)}
	}
	var out, warnings []string
	for _, entry := range entries {
		name, known := api.CapabilityName(composeText(entry))
		switch {
		case key == "cap_drop" && name == "ALL":
			return []string{"ALL"}, warnings
		case key == "cap_add" && name == "ALL":
			warnings = append(warnings, "cap_add ALL ignored: each service runs in its own microVM, and capabilities that reach the guest's platform processes are not granted; list the ones the app needs")
		case !known:
			warnings = append(warnings, fmt.Sprintf("%s %s ignored: not a Linux capability", key, name))
		case key == "cap_add" && !api.CapabilityGrantable(name):
			warnings = append(warnings, fmt.Sprintf("cap_add %s ignored: it reaches guest-init or the guest kernel the platform relies on", name))
		default:
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return slices.Compact(out), warnings
}

// composeTmpfsMounts reads tmpfs (a path or a list, each with optional
// ":size=…,mode=…,noexec") and the tmpfs-type entries of volumes.
func composeTmpfsMounts(tmpfs, volumes any) ([]api.TmpfsMount, []string) {
	var mounts []api.TmpfsMount
	var warnings []string
	var entries []any
	switch typed := tmpfs.(type) {
	case nil:
	case string:
		entries = []any{typed}
	case []any:
		entries = typed
	default:
		warnings = append(warnings, "tmpfs ignored: must be a path or a list of paths")
	}
	for _, entry := range entries {
		target, opts, _ := strings.Cut(strings.TrimSpace(composeText(entry)), ":")
		mount, warning := composeTmpfsMount(target, strings.Split(opts, ","))
		if warning != "" {
			warnings = append(warnings, warning)
			continue
		}
		mounts = append(mounts, mount)
	}
	if list, ok := volumes.([]any); ok {
		for _, entry := range list {
			volume, ok := entry.(map[string]any)
			if !ok || composeText(volume["type"]) != "tmpfs" {
				continue
			}
			var opts []string
			if settings, ok := volume["tmpfs"].(map[string]any); ok {
				if size, ok := settings["size"]; ok {
					opts = append(opts, "size="+composeText(size))
				}
				if mode, ok := settings["mode"]; ok {
					opts = append(opts, "mode="+composeTmpfsModeText(mode))
				}
			}
			mount, warning := composeTmpfsMount(composeText(volume["target"]), opts)
			if warning != "" {
				warnings = append(warnings, warning)
				continue
			}
			mounts = append(mounts, mount)
		}
	}
	slices.SortStableFunc(mounts, func(a, b api.TmpfsMount) int { return strings.Compare(a.Target, b.Target) })
	var out []api.TmpfsMount
	for _, mount := range mounts {
		switch {
		case len(out) > 0 && out[len(out)-1].Target == mount.Target:
			warnings = append(warnings, fmt.Sprintf("tmpfs %s ignored: declared twice; the first one is mounted", mount.Target))
		case len(out) == api.ComposeTmpfsMountsMax:
			warnings = append(warnings, fmt.Sprintf("tmpfs %s ignored: a service mounts at most %d", mount.Target, api.ComposeTmpfsMountsMax))
		default:
			out = append(out, mount)
		}
	}
	return out, warnings
}

func composeTmpfsMount(target string, opts []string) (api.TmpfsMount, string) {
	target = strings.TrimSpace(target)
	if strings.HasPrefix(target, "/") {
		target = path.Clean(target)
	}
	if problem := api.TmpfsTargetProblem(target); problem != "" {
		return api.TmpfsMount{}, fmt.Sprintf("tmpfs %s ignored: %s", target, problem)
	}
	mount := api.TmpfsMount{Target: target}
	for _, opt := range opts {
		key, value, _ := strings.Cut(strings.TrimSpace(opt), "=")
		switch key {
		case "":
		case "size":
			mb, err := composeMemoryMB(composeTmpfsSize(value))
			if err != nil {
				return api.TmpfsMount{}, fmt.Sprintf("tmpfs %s ignored: size %v", target, err)
			}
			mount.SizeBytes = int64(mb) << 20
		case "mode":
			digits := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(value), "0o"), "0O")
			mode, err := strconv.ParseUint(digits, 8, 32)
			if err != nil || mode > 0o7777 {
				return api.TmpfsMount{}, fmt.Sprintf("tmpfs %s ignored: mode %q must be octal permission bits such as 1777", target, value)
			}
			mount.Mode = uint32(mode)
		case "noexec":
			mount.NoExec = true
		case "exec", "nosuid", "nodev", "rw":
			// The guest mounts tmpfs nosuid,nodev and writable already.
		default:
			return api.TmpfsMount{}, fmt.Sprintf("tmpfs %s ignored: option %q is not supported; use size, mode or noexec", target, key)
		}
	}
	return mount, ""
}

// composeTmpfsModeText writes a long-syntax tmpfs.mode as octal digits. YAML
// has already decoded a number such as 0755 or 0o1777 into its value, the
// permission bits themselves; a string keeps its octal digits.
func composeTmpfsModeText(raw any) string {
	switch typed := raw.(type) {
	case int:
		if typed >= 0 {
			return strconv.FormatUint(uint64(typed), 8)
		}
	case uint64:
		return strconv.FormatUint(typed, 8)
	}
	return composeText(raw)
}

// composeTmpfsSize keeps a plain byte count a number, so composeMemoryMB
// reads it as bytes.
func composeTmpfsSize(value string) any {
	if n, err := strconv.Atoi(strings.TrimSpace(value)); err == nil {
		return n
	}
	return value
}

// composeVolumesAllTmpfs reports whether every volumes entry is a
// tmpfs-type mount, which composeTmpfsMounts applies.
func composeVolumesAllTmpfs(raw any) bool {
	list, ok := raw.([]any)
	if !ok || len(list) == 0 {
		return false
	}
	for _, entry := range list {
		volume, ok := entry.(map[string]any)
		if !ok || composeText(volume["type"]) != "tmpfs" {
			return false
		}
	}
	return true
}

// composeText formats a YAML scalar the way Compose reads it; anything else
// is "".
func composeText(raw any) string {
	text, _ := composeScalarString(raw)
	return text
}
