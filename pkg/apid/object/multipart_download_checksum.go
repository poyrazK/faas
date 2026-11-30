package object

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectchecksum"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *Service) multipartDownloadChecksum(ctx context.Context, bucket state.ObjectBucket, provider objectstorage.Provider, req objectstorage.SignRequest, nativeVersion string) (*api.ObjectMultipartDownloadChecksum, error) {
	attributes, ok := provider.(objectstorage.ObjectAttributesProvider)
	if !ok {
		return nil, objectstorage.ErrUnsupported
	}
	return readMultipartDownloadChecksum(ctx, attributes, bucket.PhysicalName, req, nativeVersion, s.CustomerObjectRequestRecorder(bucket))
}

func readMultipartDownloadChecksum(ctx context.Context, provider objectstorage.ObjectAttributesProvider, bucket string, req objectstorage.SignRequest, nativeVersion string, beforeRequest func(context.Context) error) (*api.ObjectMultipartDownloadChecksum, error) {
	input := objectstorage.ObjectAttributesRequest{
		Key: req.Key, ProviderVersionID: nativeVersion, MaxParts: api.MaxObjectS3ListItems,
		Attributes: []string{"ETag", "Checksum", "ObjectParts", "ObjectSize"},
	}
	var expectedETag, expectedVersion, composite string
	var parts []objectchecksum.Part
	var objectSize, total int64
	var count int
	for {
		if err := beforeRequest(ctx); err != nil {
			return nil, err
		}
		out, err := provider.GetObjectAttributes(ctx, bucket, input)
		if err != nil {
			// A branch misses locally before the gateway tries its inherited object.
			// Leave that read on the existing full-object verification path.
			if input.PartNumberMarker == 0 && nativeVersion == "" && errors.Is(err, objectstorage.ErrNotFound) {
				return nil, nil
			}
			var marker *objectstorage.ObjectAttributesDeleteMarker
			if errors.As(err, &marker) {
				return nil, objectstorage.ErrNotFound
			}
			return nil, err
		}
		etag := out.ETag
		if etag != "" && !strings.HasPrefix(etag, `"`) {
			// S3-compatible XML attributes may omit the quotes present in GET.
			etag = `"` + etag + `"`
		}
		if !(api.ObjectSignRequest{Method: http.MethodGet, ChecksumMode: "ENABLED", IfMatch: etag}).ValidSignedChecksumRead() || out.Size == nil || *out.Size < 0 || *out.Size > api.MaxObjectUploadBytes {
			return nil, objectstorage.ErrUnavailable
		}
		if req.IfMatch != "" && etag != req.IfMatch || nativeVersion != "" && out.ProviderVersionID != nativeVersion {
			return nil, objectstorage.ErrPreconditionFailed
		}
		if input.PartNumberMarker == 0 {
			if out.Checksums == nil || out.Checksums.Type != objectchecksum.Composite || out.Checksums.SHA256 == "" {
				return nil, nil
			}
			expectedETag, expectedVersion, objectSize = etag, out.ProviderVersionID, *out.Size
			composite = out.Checksums.SHA256
			// Once discovered, an immutable native version also pins later pages.
			if expectedVersion != "null" {
				input.ProviderVersionID = expectedVersion
			}
			if out.Parts != nil {
				count = int(out.Parts.Count)
			}
		} else if etag != expectedETag || out.ProviderVersionID != expectedVersion || *out.Size != objectSize || out.Checksums == nil || out.Checksums.Type != objectchecksum.Composite || out.Checksums.SHA256 != composite {
			return nil, objectstorage.ErrPreconditionFailed
		}
		page := out.Parts
		if page == nil || count < 1 || count > api.MaxMultipartParts || int(page.Count) != count || page.Marker != input.PartNumberMarker ||
			len(page.Parts) == 0 || len(page.Parts) > int(input.MaxParts) || len(page.Parts) > count-len(parts) {
			return nil, objectstorage.ErrUnavailable
		}
		for _, part := range page.Parts {
			if part.Number != int32(len(parts)+1) || part.Size < 1 || part.Size > api.MaxObjectSinglePutBytes || part.Size > objectSize-total ||
				!objectchecksum.ValidPart("SHA256", part.Checksums.SHA256) {
				return nil, objectstorage.ErrUnavailable
			}
			total += part.Size
			parts = append(parts, objectchecksum.Part{Number: part.Number, Size: part.Size, Value: part.Checksums.SHA256})
		}
		if !page.Truncated {
			if page.NextMarker != 0 || len(parts) != count || total != objectSize {
				return nil, objectstorage.ErrUnavailable
			}
			break
		}
		if len(parts) >= count || page.NextMarker != int32(len(parts)) {
			return nil, objectstorage.ErrUnavailable
		}
		input.PartNumberMarker = page.NextMarker
	}
	checksum, err := objectchecksum.Build(objectchecksum.Policy{Algorithm: "SHA256", Type: objectchecksum.Composite}, parts)
	if err != nil || checksum.Value != composite {
		return nil, objectstorage.ErrUnavailable
	}
	manifest := &api.ObjectMultipartDownloadChecksum{
		ChecksumSHA256: composite, Parts: make([]api.ObjectMultipartDownloadPart, 0, len(parts)),
	}
	for _, part := range parts {
		manifest.Parts = append(manifest.Parts, api.ObjectMultipartDownloadPart{
			PartNumber: part.Number, SizeBytes: part.Size, ChecksumSHA256: part.Value,
		})
	}
	return manifest, nil
}

// A resume is authorized only for a boundary in the provider-verified layout.
func validMultipartDownloadResume(manifest *api.ObjectMultipartDownloadChecksum, resume api.ObjectDownloadResumeRange) bool {
	if manifest == nil || !resume.Valid() {
		return false
	}
	var offset int64
	atBoundary := false
	for _, part := range manifest.Parts {
		atBoundary = atBoundary || offset == resume.Offset
		offset += part.SizeBytes
	}
	return atBoundary && offset == resume.SizeBytes
}
