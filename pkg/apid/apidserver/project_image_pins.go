package apidserver

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// parseProjectImagePins reads the image_pins multipart field: a JSON object
// of workload names to the digest references the CLI resolved their tags to
// (ADR-20261019120004 amendment 1). Names are lower-cased, as workload names
// match case-insensitively. Whether each pin fits its workload is checked
// with the release's other admission rules.
func parseProjectImagePins(part io.Reader) (map[string]string, *api.Problem) {
	raw, err := io.ReadAll(io.LimitReader(part, 32<<10+1))
	if err != nil || len(raw) > 32<<10 {
		return nil, api.ErrValidation("image_pins must be a small JSON object of workload names to digest references")
	}
	var pins map[string]string
	if json.Unmarshal(raw, &pins) != nil || len(pins) == 0 {
		return nil, api.ErrValidation("image_pins must be a JSON object of workload names to digest references")
	}
	if len(pins) > api.MaxProjectImagePins {
		return nil, api.ErrValidation(fmt.Sprintf("image_pins names %d workloads; at most %d may be pinned", len(pins), api.MaxProjectImagePins)).
			WithLimit(api.MaxProjectImagePins, int64(len(pins)))
	}
	out := make(map[string]string, len(pins))
	for name, pin := range pins {
		if !validProjectWorkloadName(name) || !api.ValidDeploymentImage(pin) {
			return nil, api.ErrValidation("image_pins holds an invalid workload name or a reference that is not pinned by digest")
		}
		key := strings.ToLower(name)
		if _, dup := out[key]; dup {
			return nil, api.ErrValidation("image_pins names a workload twice")
		}
		out[key] = pin
	}
	return out, nil
}
