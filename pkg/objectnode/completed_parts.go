package objectnode

import (
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectchecksum"
)

// A missing layout is valid for objects published before layouts were retained.
func validCompletedParts(o Object) bool {
	if len(o.CompletedParts) == 0 {
		return true
	}
	if len(o.CompletedParts) != o.MultipartParts {
		return false
	}
	digest := objectchecksum.Digest{
		Policy: objectchecksum.Policy{Algorithm: o.ChecksumAlgorithm, Type: o.ChecksumType},
		Value:  o.Checksum,
	}
	if !digest.Valid(o.MultipartParts) {
		return false
	}
	var previous int32
	var size int64
	for i, part := range o.CompletedParts {
		if part.Number <= previous || part.Number > api.MaxMultipartParts || part.Size < 0 ||
			part.Size > api.MaxObjectSinglePutBytes || i < len(o.CompletedParts)-1 && part.Size < api.MinMultipartPartBytes {
			return false
		}
		if digest.Empty() {
			if part.Value != "" {
				return false
			}
		} else if part.Number != int32(i+1) || part.Size == 0 || !objectchecksum.ValidPart(digest.Algorithm, part.Value) {
			return false
		}
		previous = part.Number
		size += part.Size
	}
	return size == o.Size
}
