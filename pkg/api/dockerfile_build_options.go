package api

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/onebox-faas/faas/pkg/dockerfilebase"
	"github.com/onebox-faas/faas/pkg/lazyregexp"
)

// Build-time options of a Dockerfile build (ADR-20261208130000):
// build.cache_from, network, extra_hosts, shm_size, ulimits and labels.

// dockerfileBuildRef is the character set of an image reference; values go
// into comma-separated BuildKit attributes, so commas, quotes and spaces are
// out.
var dockerfileBuildRef = lazyregexp.New(`^[A-Za-z0-9][A-Za-z0-9._/:@-]*$`)

// ValidateDockerfileBuildCacheRef checks one build.cache_from image reference.
func ValidateDockerfileBuildCacheRef(ref string) error {
	if len(ref) > DockerfileBuildRefMaxBytes || !dockerfileBuildRef.MatchString(ref) {
		return fmt.Errorf("build.cache_from %q is not an image reference", ref)
	}
	if _, err := dockerfilebase.Canonical(ref); err != nil {
		return fmt.Errorf("build.cache_from %q is not an image reference: %w", ref, err)
	}
	return nil
}

func (o *DockerfileBuildOptions) validateBuildTimeOptions() error {
	if len(o.CacheFrom) > DockerfileBuildCacheFromMax {
		return fmt.Errorf("build.cache_from has %d images; the limit is %d", len(o.CacheFrom), DockerfileBuildCacheFromMax)
	}
	for _, ref := range o.CacheFrom {
		if err := ValidateDockerfileBuildCacheRef(ref); err != nil {
			return err
		}
	}
	if o.Network != "" && o.Network != DockerfileBuildNetworkNone {
		return fmt.Errorf("build.network %q is not supported; only %q", o.Network, DockerfileBuildNetworkNone)
	}
	if err := ValidateHostEntries(o.ExtraHosts); err != nil {
		return fmt.Errorf("build.%w", err)
	}
	if o.ShmSizeMB < 0 || o.ShmSizeMB > DockerfileBuildShmSizeMaxMB {
		return fmt.Errorf("build.shm_size is %d MB; the limit is %d MB", o.ShmSizeMB, DockerfileBuildShmSizeMaxMB)
	}
	if err := validateDockerfileBuildUlimits(o.Ulimits); err != nil {
		return err
	}
	return validateDockerfileBuildLabels(o.Labels)
}

func validateDockerfileBuildUlimits(ulimits []DockerfileBuildUlimit) error {
	for i, limit := range ulimits {
		if !DockerfileBuildUlimitName(limit.Name) {
			return fmt.Errorf("build.ulimits %q is not a ulimit; use one of %s", limit.Name, strings.Join(dockerfileBuildUlimitNames, ", "))
		}
		if i > 0 && ulimits[i-1].Name >= limit.Name {
			return fmt.Errorf("build.ulimits must be sorted by name, each once")
		}
		if limit.Soft < -1 || limit.Hard < -1 {
			return fmt.Errorf("build.ulimits.%s must be -1 (unlimited) or more", limit.Name)
		}
		if limit.Name == "nofile" && (limit.Soft == -1 || limit.Hard == -1) {
			// The kernel caps RLIMIT_NOFILE at fs.nr_open; unlimited fails every RUN step.
			return fmt.Errorf("build.ulimits.nofile cannot be unlimited (-1); give a number")
		}
		if limit.Hard != -1 && (limit.Soft == -1 || limit.Soft > limit.Hard) {
			return fmt.Errorf("build.ulimits.%s soft limit %d is above its hard limit %d", limit.Name, limit.Soft, limit.Hard)
		}
	}
	return nil
}

func validateDockerfileBuildLabels(labels map[string]string) error {
	if len(labels) > DockerfileBuildLabelsMax {
		return fmt.Errorf("build.labels has %d labels; the limit is %d", len(labels), DockerfileBuildLabelsMax)
	}
	for _, key := range slices.Sorted(maps.Keys(labels)) {
		if key == "" || len(key) > DockerfileBuildLabelKeyMaxBytes || strings.ContainsRune(key, '=') ||
			strings.IndexFunc(key, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
			return fmt.Errorf("build.labels key %q must be 1 to %d bytes without spaces or '='", key, DockerfileBuildLabelKeyMaxBytes)
		}
		if value := labels[key]; len(value) > DockerfileBuildArgValueMaxBytes || strings.ContainsRune(value, '\x00') {
			return fmt.Errorf("build.labels.%s must be at most %d bytes without NUL", key, DockerfileBuildArgValueMaxBytes)
		}
	}
	if encoded, _ := json.Marshal(labels); len(encoded) > DockerfileBuildArgsEncodedMaxBytes {
		return fmt.Errorf("build.labels encode to %d bytes; the limit is %d", len(encoded), DockerfileBuildArgsEncodedMaxBytes)
	}
	return nil
}

// HasBuildTimeOptions reports whether any build-time option is set.
func (o *DockerfileBuildOptions) HasBuildTimeOptions() bool {
	return o != nil && (len(o.CacheFrom) > 0 || o.Network != "" || len(o.ExtraHosts) > 0 || o.ShmSizeMB != 0 || len(o.Ulimits) > 0 || len(o.Labels) > 0)
}

// WithoutBuildTimeOptions returns a copy without the build-time options, or
// nil when nothing else is set: what a builder guest from before
// ADR-20261208130000 applies and acknowledges.
func (o *DockerfileBuildOptions) WithoutBuildTimeOptions() *DockerfileBuildOptions {
	out := o.Clone()
	if out == nil {
		return nil
	}
	out.CacheFrom, out.Network, out.ExtraHosts, out.ShmSizeMB, out.Ulimits, out.Labels = nil, "", nil, 0, nil, nil
	if out.IsZero() {
		return nil
	}
	return out
}

// BuildKitArgs returns the buildctl flags for the build-time options, in a
// fixed order. Values were validated, so none contains a comma.
func (o *DockerfileBuildOptions) BuildKitArgs() []string {
	if o == nil {
		return nil
	}
	var argv []string
	for _, ref := range o.CacheFrom {
		argv = append(argv, "--import-cache", "type=registry,ref="+ref)
	}
	if o.Network == DockerfileBuildNetworkNone {
		argv = append(argv, "--opt", "force-network-mode=none")
	}
	if len(o.ExtraHosts) > 0 {
		hosts := make([]string, 0, len(o.ExtraHosts))
		for _, entry := range o.ExtraHosts {
			hosts = append(hosts, entry.Host+"="+entry.IP)
		}
		argv = append(argv, "--opt", "add-hosts="+strings.Join(hosts, ","))
	}
	if o.ShmSizeMB > 0 {
		argv = append(argv, "--opt", "shm-size="+strconv.FormatInt(int64(o.ShmSizeMB)<<20, 10))
	}
	if len(o.Ulimits) > 0 {
		limits := make([]string, 0, len(o.Ulimits))
		for _, limit := range o.Ulimits {
			limits = append(limits, limit.Name+"="+strconv.FormatInt(limit.Soft, 10)+":"+strconv.FormatInt(limit.Hard, 10))
		}
		argv = append(argv, "--opt", "ulimit="+strings.Join(limits, ","))
	}
	for _, key := range slices.Sorted(maps.Keys(o.Labels)) {
		argv = append(argv, "--opt", "label:"+key+"="+o.Labels[key])
	}
	return argv
}

// CacheFromRepositories returns the canonical repositories build.cache_from
// pulls, for the build registry scope.
func (o *DockerfileBuildOptions) CacheFromRepositories() []string {
	if o == nil {
		return nil
	}
	var repos []string
	for _, ref := range o.CacheFrom {
		if repo, err := dockerfilebase.Canonical(ref); err == nil && !slices.Contains(repos, repo) {
			repos = append(repos, repo)
		}
	}
	return repos
}
