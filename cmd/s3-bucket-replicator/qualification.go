package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/internal/localfile"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/s3replication"
)

func runQualification(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("qualify", flag.ContinueOnError)
	var policy s3replication.Policy
	flags.StringVar(&policy.App, "app", "", "staging app owning both disposable buckets")
	flags.StringVar(&policy.SourceBucket, "source", "", "empty private versioned staging source bucket UUID")
	flags.StringVar(&policy.TargetBucket, "target", "", "empty private versioned staging destination bucket UUID")
	commit := flags.String("commit", "", "full Git commit of the deployed candidate")
	evidencePath := flags.String("evidence", "", "output path for passing evidence")
	scratch := flags.String("scratch", "", "private staging directory")
	timeout := flags.Duration("timeout", 30*time.Minute, "deadline for the qualification run")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 || *commit == "" || *evidencePath == "" || *timeout <= 0 {
		return errors.New("provide --app, --source, --target, --commit, --evidence, and a positive timeout")
	}
	if os.Getenv("GREGALE_REPLICATION_LIVE_TEST") != "1" {
		return errors.New("set GREGALE_REPLICATION_LIVE_TEST=1 for the disposable staging pair")
	}
	policy.APIBase = os.Getenv("GREGALE_REPLICATION_API_URL")
	token := os.Getenv("GREGALE_REPLICATION_TOKEN")
	if policy.APIBase == "" || token == "" {
		return errors.New("set GREGALE_REPLICATION_API_URL and GREGALE_REPLICATION_TOKEN for staging")
	}
	policy.ID = uuid.NewString()
	policy.Prefix = "replication-qualification/" + policy.ID + "/"
	if err := policy.Validate(); err != nil {
		return err
	}
	if err := matchQualificationBuild(*commit); err != nil {
		return err
	}
	if _, err := os.Lstat(*evidencePath); !errors.Is(err, os.ErrNotExist) {
		if err == nil {
			return errors.New("qualification evidence already exists at that path")
		}
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(*evidencePath), ".gregale-replication-evidence-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name()) //nolint:errcheck
	defer file.Close()           //nolint:errcheck
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	pool, err := openReplicationPool(ctx)
	if err != nil {
		return err
	}
	defer pool.Close()
	runner := s3replication.QualificationRunner{
		Store:     s3replication.Store{Pool: pool},
		Placement: s3replication.APIPlacement{Client: api.NewClient(policy.APIBase, token), ScratchDir: *scratch},
		Progress:  func(message string) { fmt.Fprintln(os.Stderr, message) },
	}
	fmt.Fprintf(os.Stderr, "Qualification policy %s uses prefix %s\n", policy.ID, policy.Prefix)
	evidence, err := runner.Run(ctx, policy, *commit)
	if err != nil {
		return err
	}
	encoder := json.NewEncoder(file)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(evidence); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	// Publish only complete evidence, and preserve any result written by
	// another operator to the requested path while this run was active.
	return os.Link(file.Name(), *evidencePath)
}

func matchQualificationBuild(commit string) error {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return nil
	}
	for _, setting := range info.Settings {
		switch setting.Key {
		case "vcs.revision":
			if setting.Value != "" && setting.Value != commit {
				return errors.New("the worker binary does not match the qualification candidate")
			}
		case "vcs.modified":
			if setting.Value == "true" {
				return errors.New("use a worker built from a clean candidate checkout")
			}
		}
	}
	return nil
}

func runQualificationCheck(args []string) error {
	flags := flag.NewFlagSet("qualify-check", flag.ContinueOnError)
	path := flags.String("evidence", "", "path to recorded qualification evidence")
	commit := flags.String("commit", "", "full Git commit of the release candidate")
	var source, target s3replication.QualificationBackend
	flags.StringVar(&source.ID, "source-backend", "", "expected source backend ID")
	flags.StringVar(&source.Fingerprint, "source-fingerprint", "", "expected source backend fingerprint")
	flags.StringVar(&target.ID, "target-backend", "", "expected destination backend ID")
	flags.StringVar(&target.Fingerprint, "target-fingerprint", "", "expected destination backend fingerprint")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 || *path == "" {
		return errors.New("provide --evidence, --commit, and both backend IDs and fingerprints")
	}
	f, err := localfile.OpenRegular(*path)
	if err != nil {
		return err
	}
	defer f.Close() //nolint:errcheck
	if err := s3replication.CheckQualificationEvidence(f, *commit, source, target); err != nil {
		return err
	}
	fmt.Println("S3 replication qualification evidence matches the candidate and backend pair.")
	return nil
}
