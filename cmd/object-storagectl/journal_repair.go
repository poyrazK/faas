package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"

	"github.com/onebox-faas/faas/pkg/objectnode"
)

func runPrepareJournalRepair(ctx context.Context, args []string, output io.Writer) error {
	flags := flag.NewFlagSet("prepare-journal-repair", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	replica := flags.String("replica-dir", "", "paused follower that retains the journal payload")
	endpoint := flags.String("source", "", "live primary's private replication endpoint")
	region := flags.String("region", "us-east-1", "source signing region")
	finding := flags.String("finding-file", "", "exported journal scrub finding")
	bundle := flags.String("bundle", "", "new private bundle directory")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || (*replica == "") == (*endpoint == "") || *finding == "" || *bundle == "" {
		return errors.New("prepare-journal-repair requires --finding-file, --bundle and exactly one of --replica-dir or --source")
	}
	var info objectnode.JournalRepairBundle
	var err error
	if *endpoint != "" {
		source, sourceErr := objectnode.NewHTTPReplicationSource(*endpoint, *region,
			os.Getenv("FAAS_OBJECT_NODE_ACCESS_KEY_ID"), os.Getenv("FAAS_OBJECT_NODE_SECRET_ACCESS_KEY"))
		if sourceErr != nil {
			return sourceErr
		}
		info, err = objectnode.PrepareJournalRepairFromSource(ctx, source, *finding, *bundle)
	} else {
		info, err = objectnode.PrepareJournalRepair(ctx, *replica, *finding, *bundle)
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(info)
}

func runJournalRepair(ctx context.Context, args []string, output io.Writer) error {
	follower := args[0] == "replica-journal-repair"
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var scrubStateDir string
	dataHelp := "stopped primary data directory"
	if follower {
		dataHelp = "paused follower data directory"
		flags.StringVar(&scrubStateDir, "state-dir", "", "existing external replica scrub state directory")
	}
	data := flags.String("data-dir", "", dataHelp)
	bundle := flags.String("bundle", "", "prepared journal repair bundle")
	apply := flags.Bool("apply", false, "publish the verified payload and update the finding")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() != 0 || *data == "" || *bundle == "" {
		return errors.New(args[0] + " requires --data-dir and --bundle")
	}
	var info objectnode.JournalRepairReport
	var err error
	if follower {
		info, err = objectnode.ReplicaJournalRepairFromBundle(ctx, *data, *bundle, scrubStateDir, *apply)
	} else {
		info, err = objectnode.JournalRepairFromBundle(ctx, *data, *bundle, *apply)
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(info)
}
