//go:build !linux

package main

import (
	"errors"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func sandboxFsUsage(string) (sandboxproto.FsUsageResult, error) {
	return sandboxproto.FsUsageResult{}, errors.New("fs_usage needs linux")
}
