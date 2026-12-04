package api

// project_image_pins.go carries an atomic project release's tag pins
// (ADR-20261019120004 amendment 1): the CLI resolves every Compose `image:`
// tag to a digest when it plans the release and sends the pins on the scan
// and the apply, so the release deploys exactly the planned digests.

import (
	"context"
	"encoding/json"
	"mime/multipart"
)

// ProjectImagePinsField is the multipart field that carries the tag pins on
// an atomic project scan and apply.
const ProjectImagePinsField = "image_pins"

type projectImagePinsContextKey struct{}

// ContextWithProjectImagePins makes the next project scan or apply send
// image_pins, keyed by workload name.
func ContextWithProjectImagePins(ctx context.Context, pins map[string]ProjectImagePin) context.Context {
	if len(pins) == 0 {
		return ctx
	}
	clone := make(map[string]ProjectImagePin, len(pins))
	for name, pin := range pins {
		clone[name] = pin
	}
	return context.WithValue(ctx, projectImagePinsContextKey{}, clone)
}

func writeProjectImagePins(ctx context.Context, w *multipart.Writer) error {
	pins, _ := ctx.Value(projectImagePinsContextKey{}).(map[string]ProjectImagePin)
	if len(pins) == 0 {
		return nil
	}
	raw, err := json.Marshal(pins)
	if err != nil {
		return err
	}
	return w.WriteField(ProjectImagePinsField, string(raw))
}
