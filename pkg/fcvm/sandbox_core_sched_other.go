//go:build !linux

package fcvm

func probeCoreSched() error { return errCoreSchedUnsupported }

func tagCoreGroup([]int, uint64, int) (uint64, error) { return 0, errCoreSchedUnsupported }
