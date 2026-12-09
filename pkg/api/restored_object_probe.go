package api

import (
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// RestoredObjectProbe supplies the inputs needed for a durable run to execute
// a read. The stored policy authorizes the read.
type RestoredObjectProbe struct {
	Endpoint  string    `json:"endpoint"`
	Region    string    `json:"region"`
	Bucket    string    `json:"bucket"`
	Key       string    `json:"key"`
	SHA256    string    `json:"sha256"`
	ExpiresAt time.Time `json:"expires_at"`
}

var restoredObjectRequirementPattern = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`^restored:[0-9a-f]{64}:[1-9][0-9]{0,11}$`)
})

func ParseRestoredObjectPolicy(value string) (fingerprint string, deadline time.Time, ok bool) {
	if !restoredObjectRequirementPattern().MatchString(value) {
		return "", time.Time{}, false
	}
	fields := strings.Split(value, ":")
	seconds, _ := strconv.ParseInt(fields[2], 10, 64) // The pattern limits the width to 12 digits.
	return fields[1], time.Unix(seconds, 0).UTC(), true
}

// RestoredObjectRunDeadline caps a run that was authorized to collect restored
// evidence. The task start deadline and the receipt use the same cutoff.
func RestoredObjectRunDeadline(policy BindingReleasePolicy, requested time.Time) time.Time {
	for _, requirement := range policy.ObjectStorageRequirements {
		if _, deadline, ok := ParseRestoredObjectPolicy(requirement); ok && deadline.Before(requested) {
			requested = deadline
		}
	}
	return requested
}
