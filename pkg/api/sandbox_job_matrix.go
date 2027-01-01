package api

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// SandboxJobMatrix names environment variables and the values each one takes.
// A trigger starts one job for every combination (ADR-20261223224611
// amendment 4).
type SandboxJobMatrix map[string][]string

// Values stand in the names of public Checks, and a combination is stored as
// NAME=value,NAME=value.
var sandboxJobMatrixValue = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+/@:-]*$`)

func (m SandboxJobMatrix) Validate() *Problem {
	if len(m) > SandboxJobMatrixVariablesMax {
		return ErrValidation(fmt.Sprintf("matrix accepts at most %d variables", SandboxJobMatrixVariablesMax))
	}
	runs, label := 1, len(m)-1
	for _, name := range slices.Sorted(maps.Keys(m)) {
		if ValidateSecretKey(name) != nil || IsPlatformIdentityEnvKey(name) {
			return ErrValidation("each matrix variable needs a valid environment variable name")
		}
		values, longest := m[name], 0
		if len(values) == 0 {
			return ErrValidation("matrix." + name + " needs at least one value")
		}
		for i, value := range values {
			if !sandboxJobMatrixValue.MatchString(value) {
				return ErrValidation("matrix." + name + " values may contain letters, digits and . _ + / @ : - and start with a letter or digit")
			}
			if slices.Contains(values[:i], value) {
				return ErrValidation("matrix." + name + " must not repeat a value")
			}
			longest = max(longest, len(value))
		}
		label += len(name) + 1 + longest
		// Stop before a product of long lists can overflow.
		if runs *= len(values); runs > SandboxJobMatrixRunsMax {
			return ErrValidation(fmt.Sprintf("matrix may have at most %d combinations", SandboxJobMatrixRunsMax)).
				WithLimit(SandboxJobMatrixRunsMax, int64(runs))
		}
	}
	if label > SandboxJobMatrixLabelMaxBytes {
		return ErrValidation(fmt.Sprintf("a matrix combination such as NODE=22,SHARD=1 may have at most %d bytes", SandboxJobMatrixLabelMaxBytes))
	}
	return nil
}

// Combinations returns every combination as NAME=value,NAME=value with the
// names sorted, or one empty string without a matrix.
func (m SandboxJobMatrix) Combinations() []string {
	out := []string{""}
	for _, name := range slices.Sorted(maps.Keys(m)) {
		next := make([]string, 0, len(out)*len(m[name]))
		for _, prefix := range out {
			for _, value := range m[name] {
				next = append(next, strings.TrimPrefix(prefix+","+name+"="+value, ","))
			}
		}
		out = next
	}
	return out
}

// SandboxJobMatrixValues reads a combination back into its variables. It
// returns nil for an empty one.
func SandboxJobMatrixValues(combination string) map[string]string {
	if combination == "" {
		return nil
	}
	out := map[string]string{}
	for pair := range strings.SplitSeq(combination, ",") {
		name, value, _ := strings.Cut(pair, "=")
		out[name] = value
	}
	return out
}
