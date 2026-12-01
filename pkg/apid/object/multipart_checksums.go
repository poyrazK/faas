package object

import (
	"context"
	"errors"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectchecksum"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
)

var errMultipartChecksumMismatch = errors.New("multipart part checksum mismatch")

func validControlMultipartChecksum(upload state.ObjectMultipartUpload, value string) bool {
	if upload.Checksum.Empty() {
		return value == ""
	}
	return upload.Checksum.Algorithm == "SHA256" && upload.Checksum.Type == objectchecksum.Composite && objectchecksum.ValidPart("SHA256", value)
}

func controlMultipartPartSHA256(upload state.ObjectMultipartUpload, part objectstorage.MultipartPart) string {
	if upload.Checksum.Algorithm == "SHA256" && part.Checksum.Policy == upload.Checksum.Policy && objectchecksum.ValidPart("SHA256", part.Checksum.Value) {
		return part.Checksum.Value
	}
	return ""
}

func (s *Service) controlMultipartPartPage(ctx context.Context, bucket state.ObjectBucket, upload state.ObjectMultipartUpload, provider objectstorage.Provider, marker, limit int32) (objectstorage.MultipartPartsPage, error) {
	if err := s.CustomerObjectRequestRecorder(bucket)(ctx); err != nil {
		return objectstorage.MultipartPartsPage{}, err
	}
	return provider.ListMultipartParts(ctx, bucket.PhysicalName, objectstorage.MultipartListPartsRequest{
		Key: upload.Key, ProviderUploadID: upload.ProviderUploadID, PartNumberMarker: marker, Limit: limit,
	})
}

// The completion claim checks the session's part revision and outstanding
// writers after this read. The snapshot then follows the provider completion
// through any lease recovery.
func (s *Service) verifyControlMultipartParts(ctx context.Context, bucket state.ObjectBucket, upload state.ObjectMultipartUpload, provider objectstorage.Provider, parts []api.ObjectMultipartCompletedPart) (objectchecksum.Snapshot, error) {
	verified := make([]objectchecksum.Part, 0, len(parts))
	for marker := int32(0); ; {
		page, err := s.controlMultipartPartPage(ctx, bucket, upload, provider, marker, 1000)
		if err != nil {
			return objectchecksum.Snapshot{}, err
		}
		for _, part := range page.Items {
			i := len(verified)
			if i >= len(parts) || part.PartNumber != parts[i].PartNumber || part.ETag != parts[i].ETag || controlMultipartPartSHA256(upload, part) != parts[i].ChecksumSHA256 {
				return objectchecksum.Snapshot{}, errMultipartChecksumMismatch
			}
			size, err := MultipartPartSize(upload, part.PartNumber)
			if err != nil || part.SizeBytes != size {
				return objectchecksum.Snapshot{}, errMultipartChecksumMismatch
			}
			verified = append(verified, objectchecksum.Part{Number: part.PartNumber, Size: size, Value: part.Checksum.Value})
		}
		if page.NextPartNumberMarker == 0 {
			break
		}
		if page.NextPartNumberMarker <= marker || page.NextPartNumberMarker != int32(len(verified)) || len(verified) >= len(parts) {
			return objectchecksum.Snapshot{}, objectstorage.ErrUnavailable
		}
		marker = page.NextPartNumberMarker
	}
	if len(verified) != len(parts) {
		return objectchecksum.Snapshot{}, errMultipartChecksumMismatch
	}
	return objectchecksum.Build(upload.Checksum.Policy, verified)
}
