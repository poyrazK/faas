package api

import (
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/lazyregexp"
	"github.com/onebox-faas/faas/pkg/objectreadprobe"
)

const (
	// BindingTypeRestoredObject is a task evidence type. The catalog binding
	// remains object_storage and retains its separate listing/write evidence.
	BindingTypeRestoredObject = "object_storage_restore"
	ObjectStorageRestoredMode = "restored"
	RestoredObjectCheck       = "restored_object"
)

var restoredObjectRequirementPattern = lazyregexp.New(`^restored:[0-9a-f]{64}:[1-9][0-9]{0,11}$`)

// RestoredObjectProbe supplies the inputs needed for a durable run to execute
// a read. The stored policy, rather than these inputs, authorizes the read.
type RestoredObjectProbe struct {
	Endpoint  string    `json:"endpoint"`
	Region    string    `json:"region"`
	Bucket    string    `json:"bucket"`
	Key       string    `json:"key"`
	SHA256    string    `json:"sha256"`
	ExpiresAt time.Time `json:"expires_at"`
}

func (p RestoredObjectProbe) Spec(prefix string) (objectreadprobe.Spec, bool) {
	if !ValidObjectStorageBindingPrefix(prefix) {
		return objectreadprobe.Spec{}, false
	}
	return objectreadprobe.Parse(objectreadprobe.Spec{
		Prefix: prefix, Endpoint: p.Endpoint, Region: p.Region, Bucket: p.Bucket, Key: p.Key, SHA256: p.SHA256,
	}.Args(), false)
}

// Match checks the reviewed input against the exact requirement and its
// deadline before a qualification worker uses the candidate's credentials.
func (p RestoredObjectProbe) Match(prefix, requirement string, now time.Time) (objectreadprobe.Spec, bool) {
	_, deadline, required := ParseRestoredObjectPolicy(requirement)
	if !required || !deadline.After(now) {
		return objectreadprobe.Spec{}, false
	}
	spec, ok := p.Spec(prefix)
	return spec, ok && RestoredObjectPolicy(spec, p.ExpiresAt) == requirement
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

// RestoredObjectPolicy stores a fingerprint and deadline in the existing
// storage requirement map. The expected bucket, key and SHA-256 remain in
// the reviewed probe file.
func RestoredObjectPolicy(spec objectreadprobe.Spec, expiresAt time.Time) string {
	return ObjectStorageRestoredMode + ":" + spec.Fingerprint() + ":" + strconv.FormatInt(expiresAt.Unix(), 10)
}

func ParseRestoredObjectPolicy(value string) (fingerprint string, deadline time.Time, ok bool) {
	if !restoredObjectRequirementPattern.MatchString(value) {
		return "", time.Time{}, false
	}
	fields := strings.Split(value, ":")
	seconds, _ := strconv.ParseInt(fields[2], 10, 64) // The pattern limits the width to 12 digits.
	return fields[1], time.Unix(seconds, 0).UTC(), true
}
