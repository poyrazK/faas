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

// MaxProjectImagePins bounds the pins one release may carry.
const MaxProjectImagePins = 64

type projectImagePinsContextKey struct{}

// ContextWithProjectImagePins makes the next project scan or apply send
// image_pins: each workload name maps to the `repo@sha256:…` its tag
// resolved to.
func ContextWithProjectImagePins(ctx context.Context, pins map[string]string) context.Context {
	if len(pins) == 0 {
		return ctx
	}
	clone := make(map[string]string, len(pins))
	for name, pin := range pins {
		clone[name] = pin
	}
	return context.WithValue(ctx, projectImagePinsContextKey{}, clone)
}

func writeProjectImagePins(ctx context.Context, w *multipart.Writer) error {
	pins, _ := ctx.Value(projectImagePinsContextKey{}).(map[string]string)
	if len(pins) == 0 {
		return nil
	}
	raw, err := json.Marshal(pins)
	if err != nil {
		return err
	}
	return w.WriteField(ProjectImagePinsField, string(raw))
}
