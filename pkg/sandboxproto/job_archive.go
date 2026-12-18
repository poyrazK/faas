package sandboxproto

import "github.com/google/uuid"

// JobArchiveRequestPrefix distinguishes job archive grants from user persists.
// The scheduler already forwards request IDs without changing them.
const JobArchiveRequestPrefix = "job-archive/"

// JobArchiveSnapshotID scopes an attempt to a sandbox even if a session
// client supplies the same attempt ID for a different sandbox.
func JobArchiveSnapshotID(sandboxID, attemptID string) string {
	return uuid.NewSHA1(uuid.NameSpaceOID, []byte(JobArchiveRequestPrefix+sandboxID+"/"+attemptID)).String()
}
