package builderd

import (
	"fmt"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// selectFunctionImage returns what app's function adds to its runtime base
// (ADR-20261225170000), or nil. An image the build cannot honour is an error
// rather than a function that fails at its first call.
func selectFunctionImage(app state.App, fw Framework) (*api.FunctionImage, error) {
	image := app.Manifest.FunctionImage
	if app.Type != state.AppTypeFunction || image.IsZero() {
		return nil, nil
	}
	if fw == FrameworkDocker {
		return nil, fmt.Errorf("this function builds from a Dockerfile; add its packages and commands there and remove image from its config")
	}
	if err := image.Validate(app.Runtime); err != nil {
		return nil, err
	}
	return image, nil
}

func functionImageBuildLog(image *api.FunctionImage) string {
	var parts []string
	if len(image.Packages) > 0 {
		parts = append(parts, "packages "+strings.Join(image.Packages, ", "))
	}
	if n := len(image.Run); n > 0 {
		parts = append(parts, fmt.Sprintf("%d command(s)", n))
	}
	return "adding to the runtime image: " + strings.Join(parts, "; ") + "\n"
}
