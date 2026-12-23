package s3backup

import (
	"context"
	"errors"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

const listPageSize = 250

type ListedObject struct {
	Key       string
	SizeBytes int64
	ETag      string
}

type ListPage struct {
	Objects    []ListedObject
	Prefixes   []string
	NextCursor string
}

// List lists a bounded page beneath a backup prefix. A delimiter groups nested
// runs without enumerating every checkpoint inside each run.
func (t *Target) List(ctx context.Context, prefix, delimiter, cursor string) (ListPage, error) {
	var page ListPage
	in := &s3.ListObjectsV2Input{
		Bucket: &t.bucket, Prefix: &prefix, MaxKeys: aws.Int32(listPageSize),
	}
	if delimiter != "" {
		in.Delimiter = &delimiter
	}
	if cursor != "" {
		in.ContinuationToken = &cursor
	}
	out, err := t.client.ListObjectsV2(ctx, in)
	if err != nil {
		return page, err
	}
	next := aws.ToString(out.NextContinuationToken)
	if out.IsTruncated == nil || *out.IsTruncated != (next != "") || len(next) > 16<<10 ||
		len(out.Contents)+len(out.CommonPrefixes) > listPageSize {
		return page, errors.New("invalid backup inventory pagination")
	}
	for _, object := range out.Contents {
		key := aws.ToString(object.Key)
		if !strings.HasPrefix(key, prefix) || object.Size == nil || *object.Size < 0 {
			return ListPage{}, errors.New("invalid object in backup inventory")
		}
		page.Objects = append(page.Objects, ListedObject{Key: key, SizeBytes: *object.Size, ETag: aws.ToString(object.ETag)})
	}
	for _, common := range out.CommonPrefixes {
		key := aws.ToString(common.Prefix)
		relative, ok := strings.CutPrefix(key, prefix)
		if delimiter == "" || !ok || relative == "" || !strings.HasSuffix(relative, delimiter) {
			return ListPage{}, errors.New("invalid grouped prefix in backup inventory")
		}
		page.Prefixes = append(page.Prefixes, key)
	}
	page.NextCursor = next
	return page, nil
}
