package objectmultipart

import "github.com/onebox-faas/faas/pkg/api"

// PlanLayout selects an upload part size and count for the
// advertised limit. The last part can be smaller than api.MinMultipartPartBytes.
func PlanLayout(size, maxPart int64) (int64, int32, bool) {
	if size < 1 || size > api.MaxObjectUploadBytes || maxPart < 1 || maxPart > api.MaxObjectSinglePutBytes {
		return 0, 0, false
	}
	partSize := min(api.DefaultMultipartPartBytes, maxPart)
	if needed := (size + api.MaxMultipartParts - 1) / api.MaxMultipartParts; needed > partSize {
		const mib = int64(1 << 20)
		partSize = ((needed + mib - 1) / mib) * mib
	}
	if partSize < api.MinMultipartPartBytes && size > partSize || partSize > maxPart {
		return 0, 0, false
	}
	count := int32((size + partSize - 1) / partSize)
	if count < 1 || count > api.MaxMultipartParts {
		return 0, 0, false
	}
	return partSize, count, true
}
