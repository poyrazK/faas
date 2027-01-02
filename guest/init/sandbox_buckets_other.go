//go:build !linux

package main

import (
	"errors"
	"log/slog"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

type bucketHelper struct{}

func (*bucketHelper) refresh() {}

func startBucketHelper(sandboxproto.BucketMount, func(int) <-chan sandboxExit, *slog.Logger) (*bucketHelper, error) {
	return nil, errors.New("bucket folders need Linux")
}
