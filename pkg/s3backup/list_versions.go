package s3backup

import (
	"context"
	"errors"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

type VersionCursor struct {
	Key       string
	VersionID string
}

type ListedObjectVersion struct {
	Key          string
	VersionID    string
	SizeBytes    int64
	Latest       bool
	DeleteMarker bool
}

type VersionPage struct {
	Objects  []ListedObjectVersion
	Prefixes []string
	Next     VersionCursor
}

// ListVersions includes noncurrent object versions and delete markers.
func (t *Target) ListVersions(ctx context.Context, prefix, delimiter string, cursor VersionCursor) (VersionPage, error) {
	in := &s3.ListObjectVersionsInput{Bucket: &t.bucket, Prefix: &prefix, MaxKeys: aws.Int32(listPageSize)}
	if delimiter != "" {
		in.Delimiter = &delimiter
	}
	if cursor.Key != "" {
		in.KeyMarker = &cursor.Key
	}
	if cursor.VersionID != "" {
		in.VersionIdMarker = &cursor.VersionID
	}
	out, err := t.client.ListObjectVersions(ctx, in)
	if err != nil {
		return VersionPage{}, err
	}
	next := VersionCursor{Key: aws.ToString(out.NextKeyMarker), VersionID: aws.ToString(out.NextVersionIdMarker)}
	if out.IsTruncated == nil || *out.IsTruncated != (next.Key != "") ||
		next.Key == "" && next.VersionID != "" ||
		next.Key != "" && (!strings.HasPrefix(next.Key, prefix) || len(next.Key) > 1024) ||
		next.VersionID != "" && !validListedVersionID(next.VersionID) ||
		len(out.Versions)+len(out.DeleteMarkers)+len(out.CommonPrefixes) > listPageSize {
		return VersionPage{}, errors.New("invalid backup version inventory pagination")
	}
	page := VersionPage{Next: next}
	for _, version := range out.Versions {
		key, id := aws.ToString(version.Key), aws.ToString(version.VersionId)
		if !strings.HasPrefix(key, prefix) || !validListedVersionID(id) ||
			version.Size == nil || *version.Size < 0 || version.IsLatest == nil {
			return VersionPage{}, errors.New("invalid object version in backup inventory")
		}
		page.Objects = append(page.Objects, ListedObjectVersion{
			Key: key, VersionID: id, SizeBytes: *version.Size, Latest: *version.IsLatest,
		})
	}
	for _, marker := range out.DeleteMarkers {
		key, id := aws.ToString(marker.Key), aws.ToString(marker.VersionId)
		if !strings.HasPrefix(key, prefix) || !validListedVersionID(id) || marker.IsLatest == nil {
			return VersionPage{}, errors.New("invalid delete marker in backup inventory")
		}
		page.Objects = append(page.Objects, ListedObjectVersion{
			Key: key, VersionID: id, Latest: *marker.IsLatest, DeleteMarker: true,
		})
	}
	for _, common := range out.CommonPrefixes {
		key := aws.ToString(common.Prefix)
		relative, ok := strings.CutPrefix(key, prefix)
		if delimiter == "" || !ok || relative == "" || !strings.HasSuffix(relative, delimiter) {
			return VersionPage{}, errors.New("invalid grouped prefix in backup version inventory")
		}
		page.Prefixes = append(page.Prefixes, key)
	}
	return page, nil
}

func validListedVersionID(id string) bool {
	return id == "null" || ValidVersionID(id)
}
