package main

import (
	"context"
	"encoding/json"

	"github.com/onebox-faas/faas/pkg/api"
)

// ComposeLocalImage is a planned --local-images service, for main_test.
type ComposeLocalImage struct {
	Service, Image string
	Build          bool
}

// PlanComposeLocalImages plans --local-images from `docker compose config
// --format json` output; local reports which image: tags exist only on this
// machine.
func PlanComposeLocalImages(configJSON []byte, only, exclude []string, local func(image string) bool) ([]ComposeLocalImage, error) {
	var cfg composeConfig
	if err := json.Unmarshal(configJSON, &cfg); err != nil {
		return nil, err
	}
	saved := localImageInspector
	localImageInspector = func(_ context.Context, _, image string) bool { return local(image) }
	defer func() { localImageInspector = saved }()
	var out []ComposeLocalImage
	for _, img := range planComposeLocalImages(context.Background(), "", cfg, only, exclude) {
		out = append(out, ComposeLocalImage{Service: img.service, Image: img.image, Build: img.build})
	}
	return out, nil
}

// LocalImagesPlanProblem checks that a plan marks every named service.
func LocalImagesPlanProblem(plan api.PlanResponse, services ...string) error {
	images := make([]composeLocalImage, 0, len(services))
	for _, s := range services {
		images = append(images, composeLocalImage{service: s})
	}
	return localImagesPlanProblem(plan, images)
}

// LocalImagesFlagProblem is localImagesFlagProblem.
func LocalImagesFlagProblem(explicit map[string]bool) error { return localImagesFlagProblem(explicit) }
