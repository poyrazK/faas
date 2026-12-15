package registrycreds

import (
	"context"
	"fmt"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// CheckStatus is what a registry answered for one image.
type CheckStatus int

const (
	// CheckUnknown: the registry could not be reached or answered
	// something else; the deploy goes on and the pull reports it.
	CheckUnknown CheckStatus = iota
	// CheckPullable: the registry served the image's manifest.
	CheckPullable
	// CheckRefused: the registry refused the credential, or the lack of
	// one (401, 403).
	CheckRefused
	// CheckNotFound: the registry does not serve the image (404).
	CheckNotFound
)

// CheckImage is one image to resolve. AppID names the app whose credential
// the pull would use, when it exists.
type CheckImage struct {
	Image
	AppID string
}

// CheckRequest asks secretd to resolve every image with the credential its
// pull would use: one of Credentials for its host, else the app's, else the
// project's, else none (ADR-20261205140000).
type CheckRequest struct {
	AccountID   string
	ProjectID   string // empty before the project's first deploy
	Images      []CheckImage
	Credentials []api.PutAppRegistryCredentialRequest // normalized hosts
}

// CheckResult is the answer for one service.
type CheckResult struct {
	Service string
	Status  CheckStatus
}

// Checker resolves images through secretd; apid has no registry access of
// its own.
type Checker interface {
	CheckImages(ctx context.Context, req CheckRequest) ([]CheckResult, error)
}

// MaxCheckImages bounds the images one deploy checks.
const MaxCheckImages = api.MaxProjectImagePins

// Refusal turns refused and missing images into one problem naming each
// service, image and host and the fix, or nil when none is.
func Refusal(images []Image, results []CheckResult, projectSlug string) *api.Problem {
	byService := make(map[string]Image, len(images))
	for _, image := range images {
		byService[image.Service] = image
	}
	var lines []string
	for _, result := range results {
		image, ok := byService[result.Service]
		if !ok {
			continue
		}
		switch result.Status {
		case CheckRefused:
			lines = append(lines, fmt.Sprintf("service %q: %s refused to serve %s with the credential Gregale holds for it, or without one", image.Service, image.Host, image.Image))
		case CheckNotFound:
			lines = append(lines, fmt.Sprintf("service %q: %s does not serve %s", image.Service, image.Host, image.Image))
		}
	}
	if len(lines) == 0 {
		return nil
	}
	fix := fmt.Sprintf("Check the image names, then deploy with --docker-config ~/.docker after `docker login`, or run `gregale registry set --project %s --registry https://<host> --user <user> --password-stdin`.", projectSlug)
	return api.ErrRegistryImageUnavailable(strings.Join(lines, "; ") + ". " + fix)
}
