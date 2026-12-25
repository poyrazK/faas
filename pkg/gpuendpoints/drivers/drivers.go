// Package drivers lists the GPU provider adapters this build has.
package drivers

import (
	gpu "github.com/onebox-faas/faas/pkg/gpuendpoints"
	"github.com/onebox-faas/faas/pkg/gpuendpoints/runpod"
)

// All maps the driver names a backend file may use to their adapters. An
// adapter must pass providertest on a real account before a backend file names
// it in production.
func All() map[string]gpu.Factory {
	return map[string]gpu.Factory{"runpod": runpod.New}
}
