package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"time"
)

type backupPreviewReport struct {
	DryRun             bool      `json:"dry_run"`
	Prefix             string    `json:"prefix,omitempty"`
	AsOf               time.Time `json:"as_of,omitzero"`
	Objects            int       `json:"objects"`
	Bytes              int64     `json:"bytes"`
	LargestObjectKey   string    `json:"largest_object_key,omitempty"`
	LargestObjectBytes int64     `json:"largest_object_bytes"`
	MultipartObjects   int       `json:"multipart_objects"`
	Plan               string    `json:"plan,omitempty"`
}

func previewBackup(ctx context.Context, source store, selection backupSelection, bound limits, planPath string, output io.Writer) error {
	objects, err := selection.inventory(ctx, source, bound)
	if err != nil {
		return fmt.Errorf("preview backup inventory: %w", err)
	}
	if err := selection.verifyPlannedInventory(objects); err != nil {
		return err
	}
	report := backupPreviewReport{
		DryRun: true, Prefix: selection.prefix, AsOf: selection.asOf, Objects: len(objects),
	}
	for _, object := range objects {
		report.Bytes += object.Bytes
		if report.LargestObjectKey == "" || object.Bytes > report.LargestObjectBytes {
			report.LargestObjectKey, report.LargestObjectBytes = object.Key, object.Bytes
		}
		if usesSnapshotMultipart(object.Bytes) {
			report.MultipartObjects++
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if planPath != "" {
		if err := saveBackupPlan(planPath, source.scopeSHA256, selection, objects); err != nil {
			return fmt.Errorf("save backup plan: %w", err)
		}
		report.Plan = planPath
	}
	return json.NewEncoder(output).Encode(report)
}
