package main

import (
	"regexp"
	"strings"
)

// rewordedError shows a message rewritten in manifest terms while keeping
// the original error in the chain for errors.Is and errors.As.
type rewordedError struct {
	message string
	cause   error
}

func (e rewordedError) Error() string { return e.message }
func (e rewordedError) Unwrap() error { return e.cause }

// yaml.v3 reports an unknown key as "field members not found in type
// main.testSuite" and a type mismatch as "... into Go struct field
// testScenario.Timeout of type string": Go names that mean nothing to someone
// editing gregale-test.yaml.
var (
	testManifestUnknownFieldRE = regexp.MustCompile(`field (\S+) not found in type \S+`)
	testManifestStructFieldRE  = regexp.MustCompile(` into Go struct field \S+ of type (\S+)`)
)

// localIgnoredWarned keeps the local-engine note to one line per scenario,
// however many data rows or repeats run it.
var localIgnoredWarned = map[string]bool{}

// warnLocalIgnoredPlatformSettings says which declared platform settings a
// local run does not apply. The docs say so, but a scenario that passes on
// real-vm and fails locally because MY_TOKEN was never set should say why.
func warnLocalIgnoredPlatformSettings(name string, scenario testScenario) {
	if jsonOutput || localIgnoredWarned[name] {
		return
	}
	var ignored []string
	if len(scenario.Secrets) > 0 {
		ignored = append(ignored, "secrets")
	}
	if len(scenario.Services) > 0 {
		ignored = append(ignored, "services")
	}
	if scenario.Postgres {
		ignored = append(ignored, "postgres")
	}
	if len(scenario.Buckets) > 0 {
		ignored = append(ignored, "buckets")
	}
	if len(ignored) == 0 {
		return
	}
	localIgnoredWarned[name] = true
	PrintWarn(osStderr, "%s: the local engine does not apply %s; configure them for your local app (setup commands or its own environment)", name, strings.Join(ignored, ", "))
}

// testManifestYAMLError rewrites a manifest decode error in manifest terms.
func testManifestYAMLError(err error) error {
	message := strings.Replace(err.Error(), "yaml: unmarshal errors:\n  ", "", 1)
	message = testManifestUnknownFieldRE.ReplaceAllString(message, "unknown field $1")
	message = testManifestStructFieldRE.ReplaceAllString(message, " into a $1 field")
	return rewordedError{message: message, cause: err}
}
