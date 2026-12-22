package api

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"slices"
	"strings"
)

// ConfigFileDefaultMode is Compose's default config file mode.
const ConfigFileDefaultMode = 0o444

// ConfigFile is a Compose config baked into the main workload's app layer at
// Target (ADR-20261206120000), as Compose mounts a service's configs. Unlike
// a SecretFile it carries its content: a config is not a secret, and imaged
// writes it into the layer beside the app manifest, so snapshots carry it
// and a changed config is a new deployment.
type ConfigFile struct {
	// Target is the absolute path in the guest.
	Target string `json:"target"`
	// Mode is the file's permission bits; zero means ConfigFileDefaultMode.
	Mode uint32 `json:"mode,omitempty"`
	// Content is the file's bytes (base64 in JSON).
	Content []byte `json:"content"`
	// Environment, when set, names the variable or app secret whose value
	// guest-init writes at Target before the app starts, for configs
	// declared with environment: or external: (ADR-20261213183620). Content
	// is then empty and nothing is written into the layer.
	Environment string `json:"environment,omitempty"`
}

// EffectiveMode returns the permission bits the layer records.
func (f ConfigFile) EffectiveMode() uint32 {
	if f.Mode == 0 {
		return ConfigFileDefaultMode
	}
	return f.Mode
}

// configFileReserved are guest paths a config may not be written to or under:
// filesystems guest-init mounts over at boot (a baked file would be hidden),
// the directory secret files go to, and the platform's own files.
var configFileReserved = []string{
	"/proc", "/sys", "/dev", "/tmp",
	SecretFilesDir, "/run/faas", "/etc/faas",
	"/sbin/init", "/usr/local/bin/faas-runner",
}

// ConfigFileTargetProblem says why target cannot hold a config, or "" when it
// can: an absolute, clean path to a file outside the reserved paths.
func ConfigFileTargetProblem(target string) string {
	switch {
	case target == "":
		return "the target is empty"
	case !strings.HasPrefix(target, "/"):
		return fmt.Sprintf("target %q must be an absolute path", target)
	case len(target) > ConfigFileTargetMaxLen:
		return fmt.Sprintf("target %q is longer than %d characters", target[:64]+"...", ConfigFileTargetMaxLen)
	case strings.ContainsAny(target, "\x00\n\r"):
		return fmt.Sprintf("target %q contains a control character", target)
	case path.Clean(target) != target || strings.HasSuffix(target, "/") || target == "/":
		return fmt.Sprintf("target %q must be a clean path to a file (no '..', '.', '//' or trailing '/')", target)
	}
	if reserved := configFileReservedPrefix(target); reserved != "" {
		return fmt.Sprintf("target %q is under %s, which the platform manages; choose another path", target, reserved)
	}
	return ""
}

// ConfigFileTargetReserved reports whether target is a platform-managed
// path, which Compose itself would accept.
func ConfigFileTargetReserved(target string) bool {
	return configFileReservedPrefix(path.Clean(target)) != ""
}

func configFileReservedPrefix(target string) string {
	for _, reserved := range configFileReserved {
		if target == reserved || strings.HasPrefix(target, reserved+"/") {
			return reserved
		}
	}
	return ""
}

// ValidateConfigFiles checks targets, modes, sizes and the count against
// pkg/api/limits.go.
func ValidateConfigFiles(files []ConfigFile) error {
	if len(files) > ConfigFilesMax {
		return fmt.Errorf("configs has %d files; the limit is %d", len(files), ConfigFilesMax)
	}
	targets := make(map[string]struct{}, len(files))
	total := 0
	for _, file := range files {
		if problem := ConfigFileTargetProblem(file.Target); problem != "" {
			return fmt.Errorf("config: %s", problem)
		}
		if _, duplicate := targets[file.Target]; duplicate {
			return fmt.Errorf("config target %q is declared twice", file.Target)
		}
		targets[file.Target] = struct{}{}
		if file.Mode > 0o777 {
			return fmt.Errorf("config %q mode %#o must be permission bits (at most 0777)", file.Target, file.Mode)
		}
		if file.Environment != "" {
			if len(file.Content) > 0 {
				return fmt.Errorf("config %q reads %s, so it has no content of its own", file.Target, file.Environment)
			}
			if problem := ValidateSecretKey(file.Environment); problem != nil {
				return fmt.Errorf("config %q reads %q: %s", file.Target, file.Environment, problem.Detail)
			}
		}
		if len(file.Content) > ConfigFileMaxBytes {
			return fmt.Errorf("config %q is %d bytes; the limit is %d", file.Target, len(file.Content), ConfigFileMaxBytes)
		}
		total += len(file.Content)
	}
	if total > ConfigFilesTotalMaxBytes {
		return fmt.Errorf("configs total %d bytes; the limit is %d", total, ConfigFilesTotalMaxBytes)
	}
	// A config must not be written under another one: the first would have
	// to be both a file and a directory.
	for target := range targets {
		for dir := path.Dir(target); dir != "/"; dir = path.Dir(dir) {
			if _, clash := targets[dir]; clash {
				return fmt.Errorf("config target %q is under config target %q", target, dir)
			}
		}
	}
	return nil
}

// CloneConfigFiles copies the list and each file's content; nil stays nil.
func CloneConfigFiles(files []ConfigFile) []ConfigFile {
	if files == nil {
		return nil
	}
	out := make([]ConfigFile, len(files))
	for i, file := range files {
		out[i] = ConfigFile{Target: file.Target, Mode: file.Mode, Content: slices.Clone(file.Content), Environment: file.Environment}
	}
	return out
}

// SortedConfigFiles returns a copy ordered by target with each mode made
// explicit: the canonical form of a set of configs, whose order in the
// Compose file does not matter.
func SortedConfigFiles(files []ConfigFile) []ConfigFile {
	out := CloneConfigFiles(files)
	for i := range out {
		out[i].Mode = out[i].EffectiveMode()
	}
	slices.SortFunc(out, func(x, y ConfigFile) int { return cmp.Compare(x.Target, y.Target) })
	return out
}

// EqualConfigFiles reports whether two lists hold the same files, in any
// order.
func EqualConfigFiles(a, b []ConfigFile) bool {
	return ConfigFilesDigest(a) == ConfigFilesDigest(b)
}

// ConfigFilesDigest identifies a set of configs without their content: ""
// for none, else a hex SHA-256 over each file's target, mode and content in
// target order. A deployment check sends it instead of the files.
func ConfigFilesDigest(files []ConfigFile) string {
	if len(files) == 0 {
		return ""
	}
	h := sha256.New()
	for _, file := range SortedConfigFiles(files) {
		_, _ = fmt.Fprintf(h, "%d:%s\x00%o\x00%d:", len(file.Target), file.Target, file.Mode, len(file.Content))
		_, _ = h.Write(file.Content)
		if file.Environment != "" {
			// Only configs that read a variable add to the digest, so
			// existing digests are unchanged.
			_, _ = fmt.Fprintf(h, "\x00env:%s", file.Environment)
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}
