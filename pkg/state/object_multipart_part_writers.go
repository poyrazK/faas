package state

import (
	"context"
	"time"
)

// Dispatch claims an admitted transfer exactly once before provider IO. Finish
// requires validated synchronous success or qualified rejection without mutation;
// it atomically settles that transfer and its pinned receipt. No timeout proves it.
type ObjectMultipartPartMutationStore interface {
	DispatchObjectMultipartPartMutation(context.Context, ObjectBucket, string, int32, string) (ObjectBucketMutation, error)
	FinishObjectMultipartPartMutation(context.Context, ObjectBucketMutation) error
}

type ObjectMultipartPartRecoveryCandidate struct {
	Receipt     ObjectBucketMutation
	UploadID    string
	PartNumber  int32
	AttemptID   string
	CopyAttempt bool
	UnsafeUntil time.Time
}

type ObjectMultipartPartRecoveryStore interface {
	ObjectMultipartPartPutMutationStore
	ObjectMultipartPartCopyMutationStore
	ObjectMultipartPartMutationStore
	ListObjectMultipartPartRecovery(context.Context, string, int32) ([]ObjectMultipartPartRecoveryCandidate, error)
	FinishCancelledObjectMultipartPart(context.Context, ObjectBucketMutation) error
}

type multipartPartWriterKey struct {
	upload string
	part   int32
	token  string
}
type multipartPartWriter struct {
	receipt             ObjectBucketMutation
	copyIntent          *ObjectMultipartPartCopyIntent
	putIntent           *ObjectMultipartPartPutIntent
	dispatched, settled bool
}

func (w multipartPartWriter) ownedCopy() bool {
	return w.copyIntent != nil && w.copyIntent.OwnedSourceID != ""
}

func (w multipartPartWriter) ownedPut() bool {
	return w.putIntent != nil && w.putIntent.OwnedNodeProof
}

func (w multipartPartWriter) canProveOwnedPart() bool {
	return w.ownedCopy() || w.ownedPut() && w.putIntent.BodySHA256 != ""
}
