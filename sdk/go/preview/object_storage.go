package preview

import "github.com/gregale-dev/gregale-go/internal/api"

// The bucket catalog advertises the configured transfer contract.
type (
	ObjectVersion                        = api.ObjectVersion
	ObjectVersionList                    = api.ObjectVersionList
	ObjectVersionListRequest             = api.ObjectVersionListRequest
	ObjectS3CopySource                   = api.ObjectS3CopySource
	ObjectS3CopySourceList               = api.ObjectS3CopySourceList
	SetObjectS3CopySourceRequest         = api.SetObjectS3CopySourceRequest
	ObjectWriteReceipt                   = api.ObjectWriteReceipt
	ObjectWriteReceiptList               = api.ObjectWriteReceiptList
	ObjectUploadRoute                    = api.ObjectUploadRoute
	ObjectUploadRouteList                = api.ObjectUploadRouteList
	CreateObjectUploadRouteRequest       = api.CreateObjectUploadRouteRequest
	ObjectBucket                         = api.ObjectBucket
	ObjectBucketList                     = api.ObjectBucketList
	ObjectSignRequest                    = api.ObjectSignRequest
	ObjectDownloadResumeRange            = api.ObjectDownloadResumeRange
	ObjectDownloadPartResumeRange        = api.ObjectDownloadPartResumeRange
	ObjectSignedRequest                  = api.ObjectSignedRequest
	ObjectEncryption                     = api.ObjectEncryption
	ObjectMultipartUpload                = api.ObjectMultipartUpload
	ObjectMultipartUploadList            = api.ObjectMultipartUploadList
	CreateObjectMultipartUploadRequest   = api.CreateObjectMultipartUploadRequest
	ObjectMultipartPartSignRequest       = api.ObjectMultipartPartSignRequest
	ObjectMultipartCompletedPart         = api.ObjectMultipartCompletedPart
	ObjectMultipartDownloadChecksum      = api.ObjectMultipartDownloadChecksum
	ObjectMultipartDownloadPart          = api.ObjectMultipartDownloadPart
	ObjectMultipartPart                  = api.ObjectMultipartPart
	ObjectMultipartPartList              = api.ObjectMultipartPartList
	CompleteObjectMultipartUploadRequest = api.CompleteObjectMultipartUploadRequest
)
