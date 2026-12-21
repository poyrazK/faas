package api

import (
	"fmt"
	"slices"
	"strings"
)

// Ulimit is one Compose ulimits entry, at build time
// (DockerfileBuildOptions, ADR-20261208130000) or at runtime (AppManifest,
// ADR-20261208170000). -1 is unlimited.
type Ulimit struct {
	Name string `json:"name"`
	Soft int64  `json:"soft"`
	Hard int64  `json:"hard"`
}

// ulimitNames are the names Docker (go-units) accepts.
var ulimitNames = []string{
	"core", "cpu", "data", "fsize", "locks", "memlock", "msgqueue", "nice",
	"nofile", "nproc", "rss", "rtprio", "rttime", "sigpending", "stack",
}

// UlimitName reports whether name is a ulimit Docker accepts.
func UlimitName(name string) bool {
	return slices.Contains(ulimitNames, name)
}

// ValidateUlimits checks ulimits for the Compose key (build.ulimits or
// ulimits): known names, sorted and each once, soft ≤ hard, -1 unlimited.
// nofile stays at most GuestOpenFilesHardLimit, the kernel's fs.nr_open:
// above it, or unlimited, setrlimit fails.
func ValidateUlimits(key string, ulimits []Ulimit) error {
	for i, limit := range ulimits {
		if !UlimitName(limit.Name) {
			return fmt.Errorf("%s %q is not a ulimit; use one of %s", key, limit.Name, strings.Join(ulimitNames, ", "))
		}
		if i > 0 && ulimits[i-1].Name >= limit.Name {
			return fmt.Errorf("%s must be sorted by name, each once", key)
		}
		if limit.Soft < -1 || limit.Hard < -1 {
			return fmt.Errorf("%s.%s must be -1 (unlimited) or more", key, limit.Name)
		}
		if limit.Name == "nofile" {
			if limit.Soft == -1 || limit.Hard == -1 {
				return fmt.Errorf("%s.nofile cannot be unlimited (-1); give a number", key)
			}
			if limit.Hard > GuestOpenFilesHardLimit {
				return fmt.Errorf("%s.nofile hard limit %d is above the kernel's %d", key, limit.Hard, GuestOpenFilesHardLimit)
			}
		}
		if limit.Hard != -1 && (limit.Soft == -1 || limit.Soft > limit.Hard) {
			return fmt.Errorf("%s.%s soft limit %d is above its hard limit %d", key, limit.Name, limit.Soft, limit.Hard)
		}
	}
	return nil
}

// CloneUlimits copies ulimits; nil stays nil.
func CloneUlimits(ulimits []Ulimit) []Ulimit {
	return slices.Clone(ulimits)
}
