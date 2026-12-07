package api

import (
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/objectreadprobe"
)

const (
	// BindingTypeRestoredObject is a task evidence type. The catalog binding
	// remains object_storage and retains its separate listing/write evidence.
	BindingTypeRestoredObject = "object_storage_restore"
	ObjectStorageRestoredMode = "restored"
	RestoredObjectCheck       = "restored_object"
)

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

// RestoredObjectPolicy stores a fingerprint and deadline in the existing
// storage requirement map. The expected bucket, key and SHA-256 remain in
// the reviewed probe file.
func RestoredObjectPolicy(spec objectreadprobe.Spec, expiresAt time.Time) string {
	return ObjectStorageRestoredMode + ":" + spec.Fingerprint() + ":" + strconv.FormatInt(expiresAt.Unix(), 10)
}
