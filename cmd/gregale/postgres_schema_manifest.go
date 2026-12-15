package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgresschema"
)

func cmdPostgresSchemaManifest(args []string) int {
	fs := newFlagSet("postgres schema manifest", flag.ContinueOnError)
	out := fs.String("out", "", "new file for the promotion schema manifest")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if *out == "" || fs.NArg() == 0 || fs.NArg() > api.MaxPromotionPostgresSchemaBaselines {
		return printErr("Invalid schema manifest inputs", fmt.Errorf("provide --out and 1 to %d saved snapshots", api.MaxPromotionPostgresSchemaBaselines))
	}
	manifest := api.ProjectPromotionPostgresSchemaManifest{SchemaVersion: 1}
	for _, path := range fs.Args() {
		snapshot, err := readPostgresSchemaSnapshot(path)
		if err != nil {
			return printErr("Could not read schema snapshot", fmt.Errorf("use a complete version 1 snapshot at %q", path))
		}
		if manifest.EnvironmentID == "" {
			manifest.ProjectID, manifest.EnvironmentID = snapshot.Target.ProjectID, snapshot.Target.EnvironmentID
		}
		if snapshot.Target.EnvironmentID == "" || manifest.EnvironmentID != snapshot.Target.EnvironmentID ||
			manifest.ProjectID != snapshot.Target.ProjectID {
			return printErr("Invalid schema manifest inputs", errors.New("every snapshot must identify the same named project environment"))
		}
		manifest.Databases = append(manifest.Databases, api.ProjectPromotionPostgresSchemaBaseline{
			DatabaseID: snapshot.Target.DatabaseID, SHA256: postgresschema.Digest(snapshot.Objects),
		})
	}
	if !manifest.Valid() {
		return printErr("Invalid schema manifest inputs", errors.New("use one snapshot per managed database in the named environment"))
	}
	slices.SortFunc(manifest.Databases, func(a, b api.ProjectPromotionPostgresSchemaBaseline) int {
		return cmp.Compare(a.DatabaseID, b.DatabaseID)
	})
	if err := writeNewPrivateJSONFile(*out, manifest); err != nil {
		return printErr("Could not write promotion schema manifest", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(manifest))
	}
	_, _ = fmt.Fprintf(osStdout, "Saved promotion schema manifest for %d databases to %q\n", len(manifest.Databases), *out)
	return 0
}

func readPromotionPostgresSchemaManifest(path string) (*api.ProjectPromotionPostgresSchemaManifest, error) {
	content, err := readHostingSetupFile(path, api.MaxPromotionPostgresSchemaManifestBytes)
	if err != nil {
		return nil, err
	}
	return decodePromotionPostgresSchemaManifest(content)
}

func decodePromotionPostgresSchemaManifest(content string) (*api.ProjectPromotionPostgresSchemaManifest, error) {
	decoder := json.NewDecoder(strings.NewReader(content))
	decoder.DisallowUnknownFields()
	var manifest api.ProjectPromotionPostgresSchemaManifest
	var trailing any
	if decoder.Decode(&manifest) != nil || decoder.Decode(&trailing) != io.EOF || !manifest.Valid() {
		return nil, errors.New("use a version 1 manifest from postgres schema manifest")
	}
	return &manifest, nil
}

func applyRequestedPromotionSchemaGate(preview *api.ProjectEnvironmentPromotionPreviewResponse, manifest *api.ProjectPromotionPostgresSchemaManifest) bool {
	if manifest == nil || preview.PostgresSchema.Matches(*manifest) {
		return true
	}
	gate := preview.PostgresSchema
	if gate == nil || (gate.Status != "drift" && gate.Status != "unknown") || gate.NextStep == "" {
		gate = &api.ProjectPromotionPostgresSchemaGate{
			Status: "unknown", Code: "postgres_schema_verdict_unavailable",
			NextStep:  "Use a server that returns the requested PostgreSQL schema verdict and retry preflight.",
			Databases: []api.ProjectPromotionPostgresSchemaRow{},
		}
		preview.PostgresSchema = gate
	}
	preview.CanPromote = false
	preview.PromotionToken = ""
	preview.BlockingReasons = appendUniqueReason(preview.BlockingReasons, gate.NextStep)
	return false
}

func renderPromotionPostgresSchema(gate *api.ProjectPromotionPostgresSchemaGate) {
	if gate == nil {
		return
	}
	_, _ = fmt.Fprintf(osStdout, "PostgreSQL schema %s [%s]\n", gate.Status, gate.Code)
	for _, database := range gate.Databases {
		_, _ = fmt.Fprintf(osStdout, "  %s  %s [%s]\n", database.DatabaseID, database.Status, database.Code)
	}
	_, _ = fmt.Fprintln(osStdout, gate.NextStep)
}

func renderPromotionSchemaObservation(w io.Writer, stage string, check api.ProjectPromotionPostgresSchemaObservation, showNextStep bool) {
	_, _ = fmt.Fprintf(w, "  PostgreSQL schema %s %s [%s], checked %s\n",
		stage, check.Verdict.Status, check.Verdict.Code, check.CheckedAt.UTC().Format(time.RFC3339))
	if check.Verdict.ManifestSHA256 != "" {
		_, _ = fmt.Fprintf(w, "    manifest %s\n", check.Verdict.ManifestSHA256)
	}
	for _, database := range check.Verdict.Databases {
		_, _ = fmt.Fprintf(w, "    %s  %s [%s]\n", database.DatabaseID, database.Status, database.Code)
	}
	if showNextStep {
		_, _ = fmt.Fprintf(w, "    %s\n", check.Verdict.NextStep)
	}
}
