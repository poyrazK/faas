//go:build linux

package main

import (
	"errors"
	"fmt"
	"path"

	"github.com/onebox-faas/faas/pkg/api"
)

// functionImageStep is the Railpack step that adds a function's packages and
// commands to its runtime base (ADR-20261225170000).
const functionImageStep = "gregale:function-image"

// functionImageRailpackConfig puts the function's image in the railpack.json
// overlay: a step that starts at the pinned runtime base, runs the image's
// commands and becomes the deploy base, so the exported image is the runtime
// base, the additions, then the function. The step ends with a marker file,
// which tells imaged where the additions end (api.FunctionImageMarkerPath). deployOutputs is empty because the
// step is the base itself; secrets is empty because a customer command must
// not see the build's.
func functionImageRailpackConfig(config map[string]any, m api.BuildManifest) error {
	if m.FunctionImage.IsZero() {
		return nil
	}
	if !m.Function || m.RuntimeBaseRef == "" {
		return errors.New("a function image needs a function build with a runtime base")
	}
	commands, err := m.FunctionImage.Commands(m.Runtime)
	if err != nil {
		return err
	}
	steps, err := nestedObject(config, "steps")
	if err != nil {
		return fmt.Errorf("railpack.json: %w", err)
	}
	deploy, err := nestedObject(config, "deploy")
	if err != nil {
		return fmt.Errorf("railpack.json: %w", err)
	}
	run := make([]any, 0, len(commands))
	for _, command := range commands {
		run = append(run, map[string]any{"cmd": "sh -c " + shellQuote(command), "customName": command})
	}
	marker := "/" + api.FunctionImageMarkerPath
	run = append(run, map[string]any{"cmd": "sh -c " + shellQuote("mkdir -p "+path.Dir(marker)+" && : > "+marker), "customName": "finish the function image"})
	steps[functionImageStep] = map[string]any{
		"inputs":        []any{map[string]any{"image": m.RuntimeBaseRef}},
		"commands":      run,
		"secrets":       []any{},
		"deployOutputs": []any{},
	}
	deploy["base"] = map[string]any{"step": functionImageStep}
	return nil
}
