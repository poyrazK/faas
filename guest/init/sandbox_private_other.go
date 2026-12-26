//go:build !linux

package main

import (
	"errors"
	"log/slog"
)

func startPrivateAccess(*privateNames, *slog.Logger) error {
	return errors.New("private access needs Linux")
}
