package serviceadditions

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// ParseImagePins reads the image_pins multipart field of an atomic project
// release: a JSON object of workload names to the Compose image each tag pin
// came from and the digest it resolved to (ADR-20261019120004 amendment 1).
// Names are lower-cased, as workload names match case-insensitively. Whether
// each pin fits its workload is checked with the release's other admission
// rules, against the server's own scan of the uploaded source.
func ParseImagePins(part io.Reader) (map[string]api.ProjectImagePin, *api.Problem) {
	raw, err := io.ReadAll(io.LimitReader(part, api.ProjectImagePinsMaxBytes+1))
	if err != nil || len(raw) > api.ProjectImagePinsMaxBytes {
		return nil, api.ErrValidation(fmt.Sprintf("image_pins must be a JSON object of at most %d bytes", api.ProjectImagePinsMaxBytes)).
			WithLimit(api.ProjectImagePinsMaxBytes, int64(len(raw)))
	}
	var pins map[string]api.ProjectImagePin
	if json.Unmarshal(raw, &pins) != nil || len(pins) == 0 {
		return nil, api.ErrValidation("image_pins must be a JSON object of workload names to {image, digest}")
	}
	if len(pins) > api.MaxProjectImagePins {
		return nil, api.ErrValidation(fmt.Sprintf("image_pins names %d workloads; at most %d may be pinned", len(pins), api.MaxProjectImagePins)).
			WithLimit(api.MaxProjectImagePins, int64(len(pins)))
	}
	out := make(map[string]api.ProjectImagePin, len(pins))
	for name, pin := range pins {
		if name == "" || len(name) > 128 || strings.ContainsAny(name, "/\\\x00") || pin.Image == "" || !api.ValidDeploymentImage(pin.Digest) {
			return nil, api.ErrValidation("image_pins holds an invalid workload name, an empty image, or a digest that is not a pinned reference")
		}
		key := strings.ToLower(name)
		if _, dup := out[key]; dup {
			return nil, api.ErrValidation("image_pins names a workload twice")
		}
		out[key] = pin
	}
	return out, nil
}
