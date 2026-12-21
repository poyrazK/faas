package main

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"text/tabwriter"
	"time"
)

type bucketSyncPlanDiff struct {
	BeforePlanSHA256 string                    `json:"before_plan_sha256"`
	AfterPlanSHA256  string                    `json:"after_plan_sha256"`
	APIBase          string                    `json:"api_base"`
	App              string                    `json:"app"`
	Bucket           string                    `json:"bucket_id"`
	Directory        string                    `json:"directory"`
	Prefix           string                    `json:"prefix"`
	AsOf             time.Time                 `json:"as_of,omitzero"`
	Entries          []bucketSyncPlanDiffEntry `json:"entries"`
}

type bucketSyncPlanDiffEntry struct {
	Key     string                   `json:"key"`
	Changes []string                 `json:"changes"`
	Before  *bucketSyncPlanDiffState `json:"before,omitempty"`
	After   *bucketSyncPlanDiffState `json:"after,omitempty"`
}

type bucketSyncPlanDiffState struct {
	Path   string                 `json:"path,omitempty"`
	Action string                 `json:"action"`
	Remote bucketSyncRemoteObject `json:"remote"`
	Reason string                 `json:"reason,omitempty"`
}

func cmdBucketSyncDiff(args []string) int {
	if len(args) != 2 || args[0] == "" || args[1] == "" {
		PrintUsage(osStderr, bucketSyncUsage, "bucket")
		return 1
	}
	before, beforeDigest, err := readSavedBucketSyncPlan(args[0])
	if err != nil {
		return printErr("Could not read previous bucket sync plan", err)
	}
	after, afterDigest, err := readSavedBucketSyncPlan(args[1])
	if err != nil {
		return printErr("Could not read new bucket sync plan", err)
	}
	report, err := diffBucketSyncPlans(before, after)
	if err != nil {
		return printErr("Could not compare bucket sync plans", err)
	}
	report.BeforePlanSHA256 = beforeDigest
	report.AfterPlanSHA256 = afterDigest
	if jsonOutput {
		return jsonOut(writeJSON(report))
	}
	if err := renderBucketSyncPlanDiff(osStdout, report); err != nil {
		return printErr("Could not write bucket sync plan diff", err)
	}
	return 0
}

func diffBucketSyncPlans(before, after bucketSyncPlan) (bucketSyncPlanDiff, error) {
	switch {
	case before.Direction != "pull" || after.Direction != "pull":
		return bucketSyncPlanDiff{}, errors.New("diff requires two saved pull plans")
	case before.APIBase != after.APIBase:
		return bucketSyncPlanDiff{}, errors.New("saved plans belong to different API endpoints")
	case before.App != after.App || before.Bucket != after.Bucket:
		return bucketSyncPlanDiff{}, errors.New("saved plans belong to different apps or buckets")
	case before.Prefix != after.Prefix:
		return bucketSyncPlanDiff{}, errors.New("saved plans have different object prefixes")
	case before.Directory != after.Directory:
		return bucketSyncPlanDiff{}, errors.New("saved plans have different restore directories")
	case !before.AsOf.Equal(after.AsOf):
		return bucketSyncPlanDiff{}, errors.New("saved plans have different restore cutoffs")
	}

	report := bucketSyncPlanDiff{
		APIBase: after.APIBase, App: after.App, Bucket: after.Bucket, Directory: after.Directory,
		Prefix: after.Prefix, AsOf: after.AsOf, Entries: []bucketSyncPlanDiffEntry{},
	}
	previous := make(map[string]bucketSyncEntry, len(before.Entries))
	for _, entry := range before.Entries {
		previous[entry.Key] = entry
	}
	for _, current := range after.Entries {
		old, exists := previous[current.Key]
		if !exists {
			report.Entries = append(report.Entries, bucketSyncPlanDiffEntry{
				Key: current.Key, Changes: []string{"added"}, After: bucketSyncDiffState(current),
			})
			continue
		}
		delete(previous, current.Key)
		var changes []string
		if old.Remote.ETag != current.Remote.ETag || old.Remote.SizeBytes != current.Remote.SizeBytes ||
			old.Remote.VersionID != current.Remote.VersionID || old.Remote.DeleteMarker != current.Remote.DeleteMarker {
			changes = append(changes, "revision_changed")
		}
		if old.Action != current.Action || old.Path != current.Path || old.Reason != current.Reason {
			changes = append(changes, "decision_changed")
		}
		if len(changes) != 0 {
			report.Entries = append(report.Entries, bucketSyncPlanDiffEntry{
				Key: current.Key, Changes: changes, Before: bucketSyncDiffState(old), After: bucketSyncDiffState(current),
			})
		}
	}
	for key, old := range previous {
		report.Entries = append(report.Entries, bucketSyncPlanDiffEntry{
			Key: key, Changes: []string{"removed"}, Before: bucketSyncDiffState(old),
		})
	}
	slices.SortFunc(report.Entries, func(a, b bucketSyncPlanDiffEntry) int {
		return strings.Compare(a.Key, b.Key)
	})
	return report, nil
}

func bucketSyncDiffState(entry bucketSyncEntry) *bucketSyncPlanDiffState {
	return &bucketSyncPlanDiffState{Path: entry.Path, Action: entry.Action, Remote: *entry.Remote, Reason: entry.Reason}
}

func renderBucketSyncPlanDiff(w io.Writer, report bucketSyncPlanDiff) error {
	if len(report.Entries) == 0 {
		if _, err := fmt.Fprintln(w, "No changes between the saved pull plans."); err != nil {
			return err
		}
	} else {
		table := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
		_, _ = fmt.Fprintln(table, "KEY\tCHANGES\tBEFORE\tAFTER")
		for _, row := range report.Entries {
			_, _ = fmt.Fprintf(table, "%q\t%s\t%s\t%s\n", row.Key, strings.Join(row.Changes, ", "),
				formatBucketSyncPlanDiffState(row.Before), formatBucketSyncPlanDiffState(row.After))
		}
		if err := table.Flush(); err != nil {
			return err
		}
	}
	_, err := fmt.Fprintf(w, "Before plan SHA-256 %s\nAfter plan SHA-256 %s\n", report.BeforePlanSHA256, report.AfterPlanSHA256)
	return err
}

func formatBucketSyncPlanDiffState(state *bucketSyncPlanDiffState) string {
	if state == nil {
		return "—"
	}
	text := state.Action
	if !state.Remote.DeleteMarker {
		text += fmt.Sprintf(" %d bytes", state.Remote.SizeBytes)
	}
	if state.Remote.ETag != "" {
		text += fmt.Sprintf(" ETag %q", state.Remote.ETag)
	}
	if state.Remote.VersionID != "" {
		text += fmt.Sprintf(" version %q", state.Remote.VersionID)
	}
	if state.Reason != "" {
		text += fmt.Sprintf(" (%q)", state.Reason)
	}
	return text
}
