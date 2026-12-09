package main

import (
	"context"
	"fmt"
	"slices"

	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

func verifyExtraRestoreKeys(ctx context.Context, target store, entries []snapshotEntry, selection restoreSelection, prefix string, report *snapshotVerificationReport) (bool, error) {
	expected := make(map[string]bool, len(entries))
	for _, entry := range entries {
		expected[selection.destinationKey(entry.Key)] = true
	}
	var extra []string
	err := walkPrimaryListing(ctx, target, prefix, func(key string, _ types.Object) error {
		if !expected[key] {
			if len(extra) >= maxSnapshotObjects {
				return fmt.Errorf("destination listing exceeds the limit of %d unexpected keys", maxSnapshotObjects)
			}
			extra = append(extra, key)
		}
		return nil
	})
	slices.Sort(extra)
	for _, key := range extra {
		report.Issues = append(report.Issues, snapshotVerificationIssue{Key: key, Reason: "unexpected_key"})
	}
	if err != nil {
		report.Issues = append(report.Issues, snapshotVerificationIssue{Reason: "listing_error"})
		return false, fmt.Errorf("check destination listing: %w", err)
	}
	if len(extra) != 0 {
		return true, fmt.Errorf("destination contains %d unexpected key(s)", len(extra))
	}
	return true, nil
}
