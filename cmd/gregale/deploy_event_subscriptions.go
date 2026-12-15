package main

import (
	"fmt"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
)

func previewEventSubscriptions(opts diffCLIOptions) (*[]api.EventSubscriptionSpec, error) {
	if opts.NoTriggers || opts.Image != "" || opts.Cwd == "" || (opts.Environment != "" && opts.Environment != "production" && opts.Environment != "default") {
		return nil, nil
	}
	manifest, found, err := gregalemanifest.Load(opts.Cwd)
	if err != nil || !found || manifest == nil {
		return nil, err
	}
	specs := make([]api.EventSubscriptionSpec, 0, len(manifest.EventTriggers))
	for _, trigger := range manifest.EventTriggers {
		if trigger.App != "" && trigger.App != opts.Slug {
			return nil, nil
		}
		spec, err := trigger.SubscriptionSpec()
		if err != nil {
			return nil, fmt.Errorf("%s / %s: %w", trigger.Source, trigger.Type, err)
		}
		specs = append(specs, spec)
	}
	return &specs, nil
}
