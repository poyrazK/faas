//go:build !linux

package storage

import "os"

func sharedRanges(string) ([]interval, error) { return nil, errExtentsUnsupported }

func copyFileMetadata(*os.File, os.FileInfo) error { return nil }

func (*shareClone) publish() (bool, error) { return false, errDedupeUnsupported }

func (*shareClone) identity() (string, error) { return "", errDedupeUnsupported }

func (*shareClone) markOriginal(int) bool { return false }
