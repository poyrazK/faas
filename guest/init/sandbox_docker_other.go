//go:build !linux

package main

import (
	"errors"
	"log/slog"
)

// prepareDockerHost needs a Linux guest.
func prepareDockerHost(*slog.Logger) error {
	return errors.New("docker_start needs a Linux guest")
}
