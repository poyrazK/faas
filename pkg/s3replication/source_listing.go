package s3replication

import (
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
)

type sourceVersionCursor struct {
	key, version string
}

type sourceVersionCandidate struct {
	Key     string `json:"object_key"`
	Version string `json:"source_version_id"`
	ETag    string `json:"source_etag"`
	Size    int64  `json:"size_bytes"`
}

type sourceVersionPage struct {
	next                    sourceVersionCursor
	items                   []sourceVersionCandidate
	scanned, nulls, markers int
}

func validateSourceVersionPage(prefix string, cursor sourceVersionCursor, page api.ObjectVersionList, limit int) (sourceVersionPage, error) {
	next := sourceVersionCursor{page.NextKeyMarker, page.NextVersionIDMarker}
	batch := sourceVersionPage{next: next, scanned: len(page.Items), items: make([]sourceVersionCandidate, 0, len(page.Items))}
	if len(page.Items) > limit || len(page.CommonPrefixes) != 0 ||
		next.key == "" && next.version != "" || next.key != "" &&
		(len(page.Items) == 0 || !validListedSourceKey(next.key) || !strings.HasPrefix(next.key, prefix) ||
			next.key < cursor.key || next == cursor ||
			next.version != "" && next.version != "null" && !immutableID(next.version)) {
		return batch, errors.New("invalid source version page boundary")
	}
	latest := make(map[string]bool, len(page.Items))
	for _, item := range page.Items {
		if !validListedSourceKey(item.Key) || !strings.HasPrefix(item.Key, prefix) ||
			item.Key < cursor.key || item.Key == cursor.key &&
			(cursor.version == "" || item.VersionID == cursor.version) ||
			next.key != "" && item.Key > next.key {
			return batch, errors.New("source version page returned a key outside its range")
		}
		if !item.IsLatest {
			continue
		}
		if latest[item.Key] || item.VersionID != "null" && !immutableID(item.VersionID) ||
			!item.DeleteMarker && (!validETag(item.ETag) || item.SizeBytes < 0 || item.SizeBytes > api.MaxObjectUploadBytes) {
			return batch, errors.New("invalid current version in source version page")
		}
		latest[item.Key] = true
		switch {
		case item.DeleteMarker:
			batch.markers++
		case item.VersionID == "null":
			batch.nulls++
		default:
			batch.items = append(batch.items, sourceVersionCandidate{
				Key: item.Key, Version: item.VersionID, ETag: item.ETag, Size: item.SizeBytes,
			})
		}
	}
	return batch, nil
}

func validListedSourceKey(key string) bool {
	// Match the logical key rules of the version listing API.
	return key != "" && len(key) <= api.MaxObjectS3ListTextBytes && utf8.ValidString(key) &&
		strings.IndexFunc(key, func(r rune) bool { return r < ' ' || r == '\x7f' }) < 0
}
