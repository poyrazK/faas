package main

import (
	"errors"
	"flag"
	"fmt"
	"path/filepath"
)

type debugIncidentSelector struct {
	directory   string
	latest      bool
	root        string
	app         string
	environment string
}

func addDebugIncidentSelector(fs *flag.FlagSet) *debugIncidentSelector {
	selector := new(debugIncidentSelector)
	fs.StringVar(&selector.directory, "incident-dir", "", "private directory containing the saved incident")
	fs.BoolVar(&selector.latest, "latest", false, "select the newest saved incident for the app and environment")
	fs.StringVar(&selector.root, "root", ".", "directory to search with --latest (defaults to the current directory)")
	fs.StringVar(&selector.app, "app", "", "app slug for --latest (defaults to linked context)")
	fs.StringVar(&selector.environment, "environment", "", "environment for --latest")
	return selector
}

func (selector debugIncidentSelector) validate(fs *flag.FlagSet) error {
	var directorySet bool
	var selectionFlag, emptySelectionFlag string
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "incident-dir":
			directorySet = true
		case "app", "environment", "root":
			selectionFlag = f.Name
			if f.Value.String() == "" {
				emptySelectionFlag = f.Name
			}
		}
	})
	switch {
	case fs.NArg() != 0 || (selector.latest && directorySet) || (!selector.latest && selector.directory == ""):
		return errors.New("choose one incident with --incident-dir DIR or --latest")
	case !selector.latest && selectionFlag != "":
		return fmt.Errorf("--%s requires --latest", selectionFlag)
	case emptySelectionFlag != "":
		return fmt.Errorf("--%s requires a non-empty value", emptySelectionFlag)
	}
	return nil
}

func (selector debugIncidentSelector) selectDirectory() (debugIncidentListEntry, error) {
	if !selector.latest {
		path, err := filepath.Abs(selector.directory)
		return debugIncidentListEntry{IncidentDir: path}, err
	}
	report, slug, scope, err := selector.listLatestIncidents()
	if err != nil {
		return debugIncidentListEntry{}, err
	}
	if len(report.Incidents) == 0 {
		return debugIncidentListEntry{}, fmt.Errorf("no readable saved incidents for app %q in environment %q under %q", slug, scope, report.Root)
	}
	return report.Incidents[0], nil
}

func (selector debugIncidentSelector) listLatestIncidents() (report debugIncidentList, app, scope string, err error) {
	slug, scope, err := resolveDebugAppScope([]string{selector.app}, selector.environment)
	if err != nil {
		return debugIncidentList{}, "", "", err
	}
	path, err := filepath.Abs(selector.root)
	if err != nil {
		return debugIncidentList{}, "", "", err
	}
	scope = appHealthScope(scope)
	report, err = listDebugIncidents(path, slug, scope)
	return report, slug, scope, err
}

func indexDebugIncidentCaptures(root string) (map[string][]string, error) {
	dirs, err := debugIncidentDirectories(root)
	if err != nil {
		return nil, err
	}
	matches := make(map[string][]string)
	for _, path := range dirs {
		dir, err := openDebugIncidentDirectory(path, false)
		if err != nil {
			continue
		}
		digest, err := dir.originalCaptureFingerprint()
		_ = dir.root.Close()
		if err == nil {
			matches[digest] = append(matches[digest], path)
		}
	}
	return matches, nil
}

func (d *debugIncidentDirectory) originalCaptureFingerprint() (string, error) {
	data, err := d.readIncidentArtifact(debugIncidentBundleName, debugBundleReviewMaxBytes)
	if err != nil {
		return "", err
	}
	return debugVerificationIncidentDigest(data), nil
}
