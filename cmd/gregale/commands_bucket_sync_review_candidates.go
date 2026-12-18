package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"
)

const bucketSyncCandidateReviewVersion = 1

type bucketSyncCandidateReview struct {
	Version            int                              `json:"version"`
	PlanSHA256         string                           `json:"plan_sha256"`
	App                string                           `json:"app"`
	Bucket             string                           `json:"bucket_id"`
	Directory          string                           `json:"directory"`
	CandidateDirectory string                           `json:"candidate_directory"`
	AsOf               time.Time                        `json:"as_of,omitzero"`
	Ready              int                              `json:"ready"`
	NeedsAttention     int                              `json:"needs_attention"`
	Entries            []bucketSyncCandidateReviewEntry `json:"entries"`
}

type bucketSyncCandidateReviewEntry struct {
	Key       string                        `json:"key"`
	Path      string                        `json:"path"`
	VersionID string                        `json:"version_id,omitempty"`
	Status    string                        `json:"status"`
	Expected  bucketSyncFileFingerprint     `json:"expected"`
	Local     bucketSyncCandidateFileReview `json:"local"`
	Candidate bucketSyncCandidateFileReview `json:"candidate"`
}

type bucketSyncCandidateFileReview struct {
	Status      string                     `json:"status"`
	Fingerprint *bucketSyncFileFingerprint `json:"fingerprint,omitempty"`
	Detail      string                     `json:"detail,omitempty"`
}

func cmdBucketSyncReviewCandidates(args []string) int {
	if len(args) == 0 || args[0] == "" {
		PrintUsage(osStderr, bucketSyncUsage, "bucket")
		return 1
	}
	flags := newFlagSet("bucket sync review-candidates", flag.ContinueOnError)
	setFlagOutput(flags, osStderr)
	receiptPath := flags.String("receipt", "", "check candidates against an exported restore receipt")
	directory := flags.String("directory", "", "inspect a copied restore directory")
	candidates := flags.String("candidates", "", "directory containing staged recovery candidates")
	output := flags.String("out", "", "save a new recovery review")
	if err := flags.Parse(args[1:]); err != nil || flags.NArg() != 0 {
		PrintUsage(osStderr, bucketSyncUsage, "bucket")
		return 1
	}
	if *receiptPath == "" || *candidates == "" {
		return printErr("Could not review recovery candidates", errors.New("--receipt and --candidates require paths"))
	}
	for _, name := range []string{"directory", "out"} {
		if flags.Lookup(name).Value.String() == "" && flagWasSet(flags, name) {
			return printErr("Could not review recovery candidates", fmt.Errorf("--%s requires a path", name))
		}
	}
	if *directory != "" {
		absolute, err := filepath.Abs(*directory)
		if err != nil {
			return printErr("Could not resolve restore directory", err)
		}
		*directory = absolute
	}
	plan, digest, err := readSavedBucketSyncPlanAt(args[0], *directory)
	if err != nil {
		return printErr("Could not read bucket sync plan", err)
	}
	if plan.Direction != "pull" {
		return printErr("Could not review recovery candidates", errors.New("review requires a saved pull plan"))
	}
	checksums, err := readBucketSyncRestoreReceipt(*receiptPath, plan, digest)
	if err != nil {
		return printErr("Could not read bucket sync restore receipt", err)
	}
	candidatePath, err := filepath.Abs(*candidates)
	if err != nil {
		return printErr("Could not resolve candidate directory", err)
	}
	candidatePath, err = resolveBucketSyncCandidateDirectory(plan.Directory, candidatePath)
	if err != nil {
		return printErr("Could not resolve candidate directory", err)
	}
	review, err := reviewBucketSyncCandidates(context.Background(), plan, digest, candidatePath, checksums)
	if err != nil {
		return printErr("Could not review recovery candidates", err)
	}
	if *output != "" {
		if err := writeNewPrivateJSONFile(*output, review); err != nil {
			return printErr("Could not save recovery review", err)
		}
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(review)); code != 0 {
			return code
		}
	} else if err := renderBucketSyncCandidateReview(osStdout, review); err != nil {
		return printErr("Could not write recovery review", err)
	}
	if review.NeedsAttention != 0 {
		return 1
	}
	return 0
}

func reviewBucketSyncCandidates(ctx context.Context, plan bucketSyncPlan, digest, candidatePath string, checksums map[string]string) (bucketSyncCandidateReview, error) {
	source, err := openBucketSyncPullRoot(plan.Directory, false)
	if err != nil {
		return bucketSyncCandidateReview{}, fmt.Errorf("open restore directory: %w", err)
	}
	if source != nil {
		defer closeBucketResource(source)
	}
	candidates, err := openBucketSyncPullRoot(candidatePath, false)
	if err != nil {
		return bucketSyncCandidateReview{}, fmt.Errorf("open candidate directory: %w", err)
	}
	if candidates != nil {
		defer closeBucketResource(candidates)
	}
	review := bucketSyncCandidateReview{
		Version: bucketSyncCandidateReviewVersion, PlanSHA256: digest, App: plan.App, Bucket: plan.Bucket, AsOf: plan.AsOf,
		Directory: plan.Directory, CandidateDirectory: candidatePath, Entries: []bucketSyncCandidateReviewEntry{},
	}
	for _, entry := range plan.Entries {
		if entry.Action != "would_download" {
			continue
		}
		if err := ctx.Err(); err != nil {
			return bucketSyncCandidateReview{}, err
		}
		expected := bucketSyncFileFingerprint{SizeBytes: entry.Remote.SizeBytes, SHA256: checksums[entry.Path]}
		result := bucketSyncCandidateReviewEntry{
			Key: entry.Key, Path: entry.Path, VersionID: entry.Remote.VersionID, Expected: expected,
			Local:     reviewBucketSyncCandidateFile(ctx, source, entry.Path, expected),
			Candidate: reviewBucketSyncCandidateFile(ctx, candidates, entry.Path, expected),
		}
		switch {
		case result.Local.Status == "unreadable" || result.Candidate.Status == "unreadable":
			result.Status = "unreadable"
		case result.Candidate.Status == "changed":
			result.Status = "candidate_changed"
		case result.Local.Status == "missing":
			result.Status = "local_missing"
		case result.Local.Status == "verified":
			result.Status = "unchanged"
		case result.Candidate.Status == "missing":
			result.Status = "candidate_missing"
		default:
			result.Status = "ready"
		}
		switch result.Status {
		case "ready":
			review.Ready++
		case "unchanged":
		default:
			review.NeedsAttention++
		}
		review.Entries = append(review.Entries, result)
	}
	if err := ctx.Err(); err != nil {
		return bucketSyncCandidateReview{}, err
	}
	for _, directory := range []struct {
		path string
		root *os.Root
	}{{plan.Directory, source}, {candidatePath, candidates}} {
		if directory.root == nil {
			continue
		}
		opened, openErr := directory.root.Stat(".")
		current, statErr := os.Lstat(directory.path)
		if openErr != nil || statErr != nil || !current.IsDir() || !os.SameFile(opened, current) {
			return bucketSyncCandidateReview{}, fmt.Errorf("directory %q changed during review", directory.path)
		}
	}
	return review, nil
}

func reviewBucketSyncCandidateFile(ctx context.Context, root *os.Root, path string, expected bucketSyncFileFingerprint) bucketSyncCandidateFileReview {
	fingerprint, err := fingerprintBucketSyncRestoredFile(ctx, root, path, nil)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return bucketSyncCandidateFileReview{Status: "missing"}
	case errors.Is(err, errBucketSyncSourceChanged), errors.Is(err, errBucketSyncPullDestination):
		return bucketSyncCandidateFileReview{Status: "unreadable", Detail: "path is not a stable regular file"}
	case err != nil:
		return bucketSyncCandidateFileReview{Status: "unreadable", Detail: redactErrorText(err.Error())}
	case fingerprint == expected:
		return bucketSyncCandidateFileReview{Status: "verified", Fingerprint: &fingerprint}
	default:
		return bucketSyncCandidateFileReview{Status: "changed", Fingerprint: &fingerprint}
	}
}

func renderBucketSyncCandidateReview(w io.Writer, review bucketSyncCandidateReview) error {
	if len(review.Entries) == 0 {
		_, err := fmt.Fprintln(w, "No downloads in this plan.")
		return err
	}
	table := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(table, "STATUS\tPATH\tLOCAL\tCANDIDATE\tDETAIL")
	for _, entry := range review.Entries {
		var details []string
		if entry.Local.Detail != "" {
			details = append(details, "local "+entry.Local.Detail)
		}
		if entry.Candidate.Detail != "" {
			details = append(details, "candidate "+entry.Candidate.Detail)
		}
		_, _ = fmt.Fprintf(table, "%s\t%q\t%s\t%s\t%s\n", entry.Status, entry.Path, entry.Local.Status, entry.Candidate.Status, strings.Join(details, ", "))
	}
	return table.Flush()
}
