package issues

import "github.com/onebox-faas/faas/pkg/api"

// Runtime failure kinds (ADR-20261215205834). Each is the exception_type of
// a runtime-v1 occurrence, so each opens one issue per app.
const (
	RuntimeOutOfMemory    = "RuntimeOutOfMemory"
	RuntimeBootFailed     = "RuntimeBootFailed"
	RuntimeLivenessFailed = "RuntimeLivenessFailed"
	RuntimeRestartLoop    = "RuntimeRestartLoop"
)

// IsRuntimeFailureType reports whether exceptionType names a runtime failure
// kind.
func IsRuntimeFailureType(exceptionType string) bool {
	switch exceptionType {
	case RuntimeOutOfMemory, RuntimeBootFailed, RuntimeLivenessFailed, RuntimeRestartLoop:
		return true
	}
	return false
}

// runtimeIssueTitle names a runtime failure for people, not by its type. An
// OOM kill's message carries the observed and allowed memory; the title is
// display only, so the numbers never change the fingerprint.
func runtimeIssueTitle(in api.IssueEvent) string {
	switch in.ExceptionType {
	case RuntimeOutOfMemory:
		if in.Message != "" {
			return "Out of memory: " + in.Message
		}
		return "Out of memory"
	case RuntimeBootFailed:
		return "The release failed to boot"
	case RuntimeLivenessFailed:
		return "The app stopped answering and was restarted"
	case RuntimeRestartLoop:
		return "The app restarted 3 times in 5 minutes and was stopped"
	}
	return in.ExceptionType
}
