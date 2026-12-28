// Package storedworkflowtemplates embeds stored workflow definitions and their samples.
package storedworkflowtemplates

import (
	"embed"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

//go:embed webhook-enrichment scheduled-report contact-sync approval-flow
//go:embed deploy-failed-slack deploy-failed-github-issue alert-incident-io budget-stop-incident-io customer-lifecycle-slack
//go:embed issue-resolved-notify-customers customer-health-slack customer-upgrade-slack
var assets embed.FS

var Names = []string{"webhook-enrichment", "scheduled-report", "contact-sync", "approval-flow",
	"deploy-failed-slack", "deploy-failed-github-issue", "alert-incident-io", "budget-stop-incident-io", "customer-lifecycle-slack", "issue-resolved-notify-customers", "customer-health-slack", "customer-upgrade-slack"}

// Trigger summarizes how a starter's run begins, for listings: "manual",
// "schedule <cron>" or "event <source>/<event_type>". Starters triggered by a
// gregale.* source react to platform events (ADR-20261207230000).
func Trigger(name string) (string, error) {
	bundle, err := Load(name)
	if err != nil {
		return "", err
	}
	trigger := bundle.Definition.Trigger
	switch {
	case trigger == nil || trigger.Type == "" || trigger.Type == "manual":
		return "manual", nil
	case trigger.Type == "schedule":
		return "schedule " + trigger.Schedule, nil
	case trigger.Type == "event":
		return "event " + trigger.Source + "/" + trigger.EventType, nil
	default:
		return trigger.Type, nil
	}
}

// Materialize writes a starter into a new directory, refusing existing paths.
func Materialize(name, destination string) (files []string, err error) {
	known := false
	for _, candidate := range Names {
		known = known || name == candidate
	}
	if !known {
		return nil, fmt.Errorf("unknown stored workflow template %q", name)
	}
	source, err := fs.Sub(assets, name)
	if err != nil {
		return nil, err
	}
	entries, err := fs.ReadDir(source, ".")
	if err != nil {
		return nil, err
	}
	if err := os.Mkdir(destination, 0700); err != nil {
		return nil, fmt.Errorf("create a new destination directory: %w", err)
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(destination)
		}
	}()
	for _, entry := range entries {
		data, readErr := fs.ReadFile(source, entry.Name())
		if readErr != nil {
			return nil, readErr
		}
		file, writeErr := os.OpenFile(filepath.Join(destination, entry.Name()), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if writeErr != nil {
			return nil, writeErr
		}
		_, writeErr = file.Write(data)
		closeErr := file.Close()
		if writeErr != nil {
			return nil, writeErr
		}
		if closeErr != nil {
			return nil, closeErr
		}
		files = append(files, entry.Name())
	}
	return files, nil
}
