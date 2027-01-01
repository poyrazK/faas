//go:build !linux

package fcvm

import (
	"errors"
	"os"
)

func openVolumeGate(volumeGateEnsure, func(*os.File) error) (volumeGate, error) {
	return nil, errors.New("fcvm: gating volume accesses needs Linux")
}
