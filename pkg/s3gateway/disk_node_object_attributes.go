package s3gateway

import (
	"context"
	"errors"
	"net/http"
	"sort"

	"github.com/onebox-faas/faas/pkg/objectnode"
	"github.com/onebox-faas/faas/pkg/objectstorage"
)

func (h *DiskHandler) objectAttributes(w *replicaResponse, r *http.Request, bucket, key, id string) {
	input, err := objectAttributesRequest(r, key)
	if err != nil {
		if errors.Is(err, objectstorage.ErrUnsupported) {
			h.unsupported(w, r, id)
		} else {
			writeS3Error(w, http.StatusBadRequest, "InvalidArgument", "The object attributes request is invalid.", r.URL.Path, id)
		}
		return
	}
	o, file, snapshot, err := h.config.Store.GetWithReplicaSnapshot(bucket, key)
	if err != nil {
		h.failure(w, r, id, err)
		return
	}
	_ = file.Close()

	out := objectstorage.ObjectAttributes{LastModified: o.Modified}
	for _, attribute := range input.Attributes {
		switch attribute {
		case "ETag":
			out.ETag = o.ETag
		case "ObjectSize":
			out.Size = &o.Size
		case "StorageClass":
			out.StorageClass = "STANDARD"
		case "Checksum":
			if o.Checksum != "" {
				checksums := diskAttributeChecksums(o.ChecksumAlgorithm, o.Checksum)
				checksums.Type = o.ChecksumType
				out.Checksums = &checksums
			}
		case "ObjectParts":
			out.Parts = diskAttributeParts(o, input.PartNumberMarker, input.MaxParts)
		}
	}
	w.waitForReadSnapshot = func(ctx context.Context) error {
		return h.config.Store.WaitForReplicaCommit(ctx, snapshot)
	}
	writeObjectAttributes(w, id, out)
}

func diskAttributeParts(o objectnode.Object, marker, limit int32) *objectstorage.ObjectAttributeParts {
	parts := o.CompletedParts
	if len(parts) == 0 {
		return nil
	}
	start := sort.Search(len(parts), func(i int) bool { return parts[i].Number > marker })
	end := min(start+int(limit), len(parts))
	page := &objectstorage.ObjectAttributeParts{
		Count: int32(len(parts)), Marker: marker, MaxParts: limit, Truncated: end < len(parts),
		Parts: make([]objectstorage.ObjectAttributePart, 0, end-start),
	}
	if page.Truncated {
		page.NextMarker = parts[end-1].Number
	}
	for _, part := range parts[start:end] {
		page.Parts = append(page.Parts, objectstorage.ObjectAttributePart{
			Number: part.Number, Size: part.Size, Checksums: diskAttributeChecksums(o.ChecksumAlgorithm, part.Value),
		})
	}
	return page
}

func diskAttributeChecksums(algorithm, value string) objectstorage.ObjectChecksums {
	var checksums objectstorage.ObjectChecksums
	switch algorithm {
	case "CRC32":
		checksums.CRC32 = value
	case "CRC32C":
		checksums.CRC32C = value
	case "CRC64NVME":
		checksums.CRC64NVME = value
	case "SHA1":
		checksums.SHA1 = value
	case "SHA256":
		checksums.SHA256 = value
	}
	return checksums
}
