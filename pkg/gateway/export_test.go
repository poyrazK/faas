package gateway

// TakeEdgePlacement exposes gatewayd-internal's handling of the edge's
// placement request to the external forward-path tests (ADR-20261031105055).
var TakeEdgePlacement = takeEdgePlacement

// RecordEdgeSecretHeader exposes the sealed request header hand-off to the
// external forward-path tests (ADR-20261110210000 slice 3i).
var RecordEdgeSecretHeader = recordEdgeSecretHeader

// ValidateDispatchMetadata exposes validateInvocationAttemptMetadata for a
// dispatch with the given source, identity, lineage and cron id.
func ValidateDispatchMetadata(source, invocationID, replayedFrom, cronID string, attempt int) error {
	return validateInvocationAttemptMetadata(invocationDispatchRequest{Source: source, InvocationID: invocationID,
		InvocationReplayedFrom: replayedFrom, CronID: cronID, InvocationAttempt: attempt})
}
