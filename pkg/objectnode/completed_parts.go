package objectnode

import (
	"encoding/base64"
	"encoding/binary"
	"net/http"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectchecksum"
)

// Version-1 readers preserve the Headers map in sealed records. A nil-valued
// entry survives canonical encoding and replication, and net/http emits no
// header for it. Use a private key prefix outside the accepted S3 metadata
// namespace so old nodes can serve and replay the same object during rollout.
const completedPartsRecordPrefix = "X-Gregale-Completed-Parts-V1-"
const completedPartFieldsBytes = 10 // Big-endian uint16 number and uint64 size, then raw checksum bytes.

func (o *Object) storeCompletedParts() error {
	if len(o.CompletedParts) == 0 || !validCompletedParts(*o) {
		return ErrCorrupt
	}
	width := completedPartFieldsBytes + completedPartChecksumBytes(o.ChecksumAlgorithm)
	data := make([]byte, len(o.CompletedParts)*width)
	for i, part := range o.CompletedParts {
		record := data[i*width : (i+1)*width]
		binary.BigEndian.PutUint16(record, uint16(part.Number))
		binary.BigEndian.PutUint64(record[2:], uint64(part.Size))
		if _, err := base64.StdEncoding.Decode(record[completedPartFieldsBytes:], []byte(part.Value)); err != nil {
			return ErrCorrupt
		}
	}
	if o.Headers == nil {
		o.Headers = make(http.Header)
	}
	o.Headers[completedPartsRecordPrefix+base64.RawURLEncoding.EncodeToString(data)] = nil
	return nil
}

func (o *Object) loadCompletedParts() bool {
	for name, values := range o.Headers {
		encoded, found := strings.CutPrefix(name, completedPartsRecordPrefix)
		if !found {
			continue
		}
		if values != nil || len(o.CompletedParts) != 0 || o.MultipartParts < 1 || o.MultipartParts > api.MaxMultipartParts {
			return false
		}
		width := completedPartFieldsBytes + completedPartChecksumBytes(o.ChecksumAlgorithm)
		if len(encoded) != base64.RawURLEncoding.EncodedLen(o.MultipartParts*width) {
			return false
		}
		data, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
		if err != nil || len(data) != o.MultipartParts*width {
			return false
		}
		o.CompletedParts = make([]objectchecksum.Part, o.MultipartParts)
		for i := range o.CompletedParts {
			record := data[i*width : (i+1)*width]
			o.CompletedParts[i] = objectchecksum.Part{
				Number: int32(binary.BigEndian.Uint16(record)),
				Size:   int64(binary.BigEndian.Uint64(record[2:])),
				Value:  base64.StdEncoding.EncodeToString(record[completedPartFieldsBytes:]),
			}
		}
	}
	return validCompletedParts(*o)
}

func completedPartChecksumBytes(algorithm string) int {
	if digest := objectchecksum.NewHash(algorithm); digest != nil {
		return digest.Size()
	}
	return 0
}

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
