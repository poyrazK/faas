//go:build !linux

package main

import (
	"errors"
	"log/slog"
)

// startDockerMirrorRelay needs a Linux guest.
func startDockerMirrorRelay(int, uint32) error {
	return errors.New("the Docker Hub cache relay needs a Linux guest")
}

// prepareDockerHost needs a Linux guest.
func prepareDockerHost(*slog.Logger, bool) error {
	return errors.New("docker_start needs a Linux guest")
}
