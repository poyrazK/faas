package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

var errBucketSyncPullDestination = errors.New("local destination conflicts with the pull plan")

func planBucketSyncPull(ctx context.Context, c bucketSyncLister, plan *bucketSyncPlan, verify bool) error {
	root, err := openBucketSyncPullRoot(plan.Directory, false)
	if err != nil {
		return err
	}
	if root != nil {
		defer closeBucketResource(root)
	}
	if plan.AsOf.IsZero() {
		err = listBucketSyncCurrentObjects(ctx, c, plan)
	} else {
		versions, ok := c.(bucketSyncVersionLister)
		if !ok {
			return errors.New("the client cannot list retained object versions")
		}
		err = listBucketSyncHistory(ctx, versions, plan)
	}
	if err != nil {
		return err
	}
	collisions := bucketSyncPullCollisions(plan.Entries)
	for i := range plan.Entries {
		entry := &plan.Entries[i]
		switch {
		case entry.Remote.DeleteMarker:
			continue
		case entry.Path == "":
			entry.Action, entry.Reason = "blocked", "key does not map to a local file"
		case collisions[entry.Path]:
			entry.Action, entry.Reason = "blocked", "planned paths conflict"
		default:
			if err := inspectBucketSyncPullPath(root, entry, verify); err != nil {
				return err
			}
		}
	}
	return nil
}

func listBucketSyncCurrentObjects(ctx context.Context, c bucketSyncLister, plan *bucketSyncPlan) error {
	keys := make(map[string]bool)
	return walkBucketSyncObjects(ctx, c, plan, "source", func(object api.BucketObject) error {
		if keys[object.Key] {
			return fmt.Errorf("source listing returned duplicate key %q", object.Key)
		}
		keys[object.Key] = true
		plan.Entries = append(plan.Entries, bucketSyncEntry{
			Key: object.Key, Path: bucketSyncPullPath(plan.Prefix, object.Key),
			Remote: &bucketSyncRemoteObject{SizeBytes: object.SizeBytes, ETag: object.ETag},
		})
		return nil
	})
}

func bucketSyncPullPath(prefix, key string) string {
	name, ok := strings.CutPrefix(key, prefix)
	if !ok || !objectstorage.ValidRequestKey(key) || name == "." || !fs.ValidPath(name) {
		return ""
	}
	if _, err := filepath.Localize(name); err != nil {
		return ""
	}
	return name
}

func bucketSyncPullCollisions(entries []bucketSyncEntry) map[string]bool {
	// Saved plans can be applied on a different filesystem. Use portable
	// path identity for conflict checks while retaining the original names.
	fold := cases.Fold()
	paths := make(map[string][]string, len(entries))
	for _, entry := range entries {
		if entry.Path != "" && !entry.Remote.DeleteMarker {
			key := norm.NFC.String(fold.String(norm.NFC.String(entry.Path)))
			paths[key] = append(paths[key], entry.Path)
		}
	}
	conflicts := make(map[string]bool)
	for key, originals := range paths {
		if len(originals) > 1 {
			for _, original := range originals {
				conflicts[original] = true
			}
		}
		for parent := path.Dir(key); parent != "."; parent = path.Dir(parent) {
			if parents := paths[parent]; len(parents) != 0 {
				for _, original := range originals {
					conflicts[original] = true
				}
				for _, original := range parents {
					conflicts[original] = true
				}
			}
		}
	}
	return conflicts
}

func inspectBucketSyncPullPath(root *os.Root, entry *bucketSyncEntry, verify bool) error {
	if root != nil {
		parent, err := openBucketSyncPullDirectory(root, path.Dir(entry.Path), false)
		if err == nil {
			info, statErr := parent.Lstat(path.Base(entry.Path))
			_ = parent.Close()
			if statErr == nil {
				switch {
				case !info.Mode().IsRegular():
					entry.Action, entry.Reason = "blocked", "local path is not a regular file"
				case verify:
					entry.Local = &bucketSyncLocalFile{Path: entry.Path, SizeBytes: info.Size()}
					entry.Action = "needs_verification"
					if entry.Local.SizeBytes != entry.Remote.SizeBytes {
						entry.Action, entry.Reason = "differs", "sizes differ"
					}
				default:
					entry.Action = "already_present"
				}
				return nil
			}
			err = statErr
		}
		if errors.Is(err, errBucketSyncPullDestination) {
			entry.Action, entry.Reason = "blocked", "local parent is not a real directory"
			return nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("inspect local path %q: %w", entry.Path, err)
		}
	}
	if !validBucketSyncPullObject(entry.Remote) {
		entry.Action, entry.Reason = "blocked", "source requires a strong ETag and a supported object size"
		return nil
	}
	entry.Action = "would_download"
	return nil
}

// A plan can target a directory that does not exist yet. Open through the
// nearest existing ancestor when applying that plan, without following links
// in directories created underneath it.
func openBucketSyncPullRoot(directory string, create bool) (*os.Root, error) {
	root, err := openBucketSyncPullAncestor(directory)
	if err != nil || root.Name() == directory {
		return root, err
	}
	defer closeBucketResource(root)
	if !create {
		return nil, nil
	}
	relative, err := filepath.Rel(root.Name(), directory)
	if err != nil {
		return nil, err
	}
	return openBucketSyncPullDirectory(root, filepath.ToSlash(relative), true)
}

func openBucketSyncPullAncestor(directory string) (*os.Root, error) {
	ancestor := directory
	for {
		_, err := os.Lstat(ancestor)
		if !errors.Is(err, fs.ErrNotExist) {
			if err != nil {
				return nil, err
			}
			return openBucketSyncRoot(ancestor)
		}
		next := filepath.Dir(ancestor)
		if next == ancestor {
			return nil, err
		}
		ancestor = next
	}
}

func openBucketSyncPullDirectory(root *os.Root, relative string, create bool) (*os.Root, error) {
	parent, err := walkBucketSyncPullDirectory(root, relative, create)
	if err != nil && parent != nil {
		_ = parent.Close()
		return nil, err
	}
	return parent, err
}

// If a component is missing, return the nearest open ancestor with the
// lookup error so read-only checks can inspect its filesystem.
func walkBucketSyncPullDirectory(root *os.Root, relative string, create bool) (*os.Root, error) {
	parent, err := root.OpenRoot(".")
	if err != nil || relative == "." {
		return parent, err
	}
	for name := range strings.SplitSeq(relative, "/") {
		_, err := parent.Lstat(name)
		if create && errors.Is(err, fs.ErrNotExist) {
			err = parent.Mkdir(name, 0755)
			if err == nil || errors.Is(err, fs.ErrExist) {
				err = syncBucketSyncPullDirectory(parent)
			}
		}
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return parent, err
			}
			_ = parent.Close()
			return nil, err
		}
		next, err := openArtifactTaskDirectory(parent, name)
		_ = parent.Close()
		if err != nil {
			return nil, fmt.Errorf("%w: %q is not a stable directory", errBucketSyncPullDestination, name)
		}
		parent = next
	}
	return parent, nil
}

func bucketSyncPullRequest(entry bucketSyncEntry) api.ObjectSignRequest {
	if entry.Remote.VersionID != "" {
		return api.ObjectSignRequest{Method: http.MethodGet, Key: entry.Key, VersionID: entry.Remote.VersionID}
	}
	return api.ObjectSignRequest{Method: http.MethodGet, Key: entry.Key, IfMatch: entry.Remote.ETag, ChecksumMode: "ENABLED"}
}

func validBucketSyncPullObject(remote *bucketSyncRemoteObject) bool {
	selected := api.ObjectSignRequest{Method: http.MethodGet, IfMatch: remote.ETag, ChecksumMode: "ENABLED"}
	return remote.SizeBytes <= api.MaxObjectUploadBytes && selected.ValidSignedChecksumRead()
}
