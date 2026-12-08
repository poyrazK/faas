package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"
)

const maxSnapshotCheckpointBytes = 128 << 20

var snapshotMultipartKey = []byte("multipart")

type snapshotCheckpoint struct {
	db         *bolt.DB
	bucketName []byte
}

type snapshotMultipartCheckpoint struct {
	snapshotCheckpoint
	multipart *snapshotMultipartState
}

func snapshotBucketScope(buckets ...bucket) string {
	fields := make([]string, 0, 3*len(buckets))
	for _, b := range buckets {
		fields = append(fields, strings.TrimSuffix(strings.ToLower(b.endpoint), "/"), b.region, b.name)
	}
	return digest([]byte(strings.Join(fields, "\x00")))
}

func openSnapshotCheckpoint(path string, bucketName []byte) (snapshotCheckpoint, error) {
	db, err := bolt.Open(path, 0600, &bolt.Options{Timeout: 2 * time.Second, OpenFile: openPrivateCheckpointFile})
	if err != nil {
		return snapshotCheckpoint{}, err
	}
	checkpoint := snapshotCheckpoint{db: db, bucketName: bucketName}
	empty := false
	err = db.View(func(tx *bolt.Tx) error {
		bucket := tx.Bucket(bucketName)
		if bucket == nil {
			if name, _ := tx.Cursor().First(); name != nil {
				return errors.New("file belongs to a different checkpoint type")
			}
			empty = true
		}
		return nil
	})
	if err == nil && empty {
		// Persist the new file's directory entry before it can authorize a write.
		dir, _ := splitSnapshotFilePath(path)
		err = syncSnapshotDirectory(dir)
	}
	if err != nil {
		_ = db.Close()
		return snapshotCheckpoint{}, err
	}
	return checkpoint, nil
}

func syncSnapshotDirectory(path string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}

func openSnapshotMultipartCheckpoint(path string, bucketName []byte) (snapshotMultipartCheckpoint, error) {
	common, err := openSnapshotCheckpoint(path, bucketName)
	if err != nil {
		return snapshotMultipartCheckpoint{}, err
	}
	checkpoint := snapshotMultipartCheckpoint{snapshotCheckpoint: common}
	err = checkpoint.db.View(func(tx *bolt.Tx) error {
		bucket := tx.Bucket(bucketName)
		if bucket == nil {
			return nil
		}
		if data := bucket.Get(snapshotMultipartKey); data != nil {
			var upload snapshotMultipartState
			if len(data) > 64<<10 || json.Unmarshal(data, &upload) != nil || !upload.valid() {
				return errors.New("invalid checkpoint multipart upload")
			}
			checkpoint.multipart = &upload
		}
		return nil
	})
	if err != nil {
		_ = checkpoint.db.Close()
		return snapshotMultipartCheckpoint{}, err
	}
	return checkpoint, nil
}

func openPrivateCheckpointFile(path string, flags int, mode os.FileMode) (*os.File, error) {
	info, err := os.Lstat(path)
	if err == nil && !info.Mode().IsRegular() {
		return nil, errors.New("checkpoint must be a regular file")
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	file, err := os.OpenFile(path, flags, mode)
	if err != nil {
		return nil, err
	}
	info, err = file.Stat()
	if err == nil {
		var current os.FileInfo
		current, err = os.Lstat(path)
		if err == nil && (!current.Mode().IsRegular() || !os.SameFile(info, current) ||
			runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0) {
			err = errors.New("checkpoint must be a private regular file")
		}
		if err == nil && info.Size() > maxSnapshotCheckpointBytes {
			err = errors.New("checkpoint exceeds the file size limit")
		}
	}
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	return file, nil
}

func (c *snapshotMultipartCheckpoint) saveMultipart(upload *snapshotMultipartState) error {
	if c == nil {
		return nil
	}
	if err := c.db.Update(func(tx *bolt.Tx) error {
		bucket := tx.Bucket(c.bucketName)
		if upload == nil {
			return bucket.Delete(snapshotMultipartKey)
		}
		data, err := json.Marshal(upload)
		if err != nil {
			return err
		}
		return bucket.Put(snapshotMultipartKey, data)
	}); err != nil {
		return fmt.Errorf("save multipart progress: %w", err)
	}
	c.multipart = upload
	return nil
}
