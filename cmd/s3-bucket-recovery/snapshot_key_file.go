package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"unicode/utf8"
)

const maxSnapshotKeyFileBytes = maxManifestBytes

func (keys *snapshotKeySet) addFromFile(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("snapshot key file must be a regular file")
	}
	if info.Size() > maxSnapshotKeyFileBytes {
		return errors.New("snapshot key file exceeds the size limit")
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	body, err := io.ReadAll(io.LimitReader(file, maxSnapshotKeyFileBytes+1))
	if err != nil {
		return err
	}
	if len(body) > maxSnapshotKeyFileBytes {
		return errors.New("snapshot key file exceeds the size limit")
	}
	if !utf8.Valid(body) {
		return errors.New("snapshot key file must contain valid UTF-8")
	}

	decoder := json.NewDecoder(bytes.NewReader(body))
	if start, err := decoder.Token(); err != nil || start != json.Delim('[') {
		return errors.New("snapshot key file must contain a nonempty JSON array")
	}
	count := 0
	for decoder.More() {
		count++
		token, err := decoder.Token()
		if err != nil {
			return fmt.Errorf("decode snapshot key file entry %d: %w", count, err)
		}
		key, ok := token.(string)
		if !ok {
			return fmt.Errorf("snapshot key file entry %d must be a string", count)
		}
		if err := keys.add(key); err != nil {
			return fmt.Errorf("snapshot key file entry %d: %w", count, err)
		}
	}
	if _, err := decoder.Token(); err != nil {
		return fmt.Errorf("finish snapshot key file array: %w", err)
	}
	if count == 0 {
		return errors.New("snapshot key file must contain a nonempty JSON array")
	}
	if _, err := decoder.Token(); err != io.EOF {
		return errors.New("snapshot key file must contain a single JSON array")
	}
	return nil
}
