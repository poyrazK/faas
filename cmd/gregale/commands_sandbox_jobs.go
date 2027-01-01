package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/workspacearchive"
)

const sandboxJobRunUsage = "usage: gregale sandbox job run [--check] [--repo OWNER/REPO | --source DIR | --snapshot ID] [flags] -- PROGRAM [ARG...]\n" +
	"       gregale sandbox job run --file PATH [--check] [--detach] [--out PATH] [--key KEY]"

func cmdSandboxJobs(args []string) int {
	const command = "sandbox-jobs"
	parent, _ := lookupCliCommand(command)
	if len(args) == 0 || sandboxJobHelp(args) {
		PrintUsage(os.Stderr, "usage: gregale sandbox job <run|list|get|wait|logs|retry|cancel|artifact|report|compare|debug|patch|secret|definition|trigger>", "sandbox-jobs")
		return 0
	}
	switch args[0] {
	case "run":
		return cmdSandboxJobRun(args[1:])
	case "list":
		return cmdSandboxJobList(args[1:])
	case "rerun":
		return cmdSandboxJobRerun(args[1:])
	case "wait":
		return cmdSandboxJobWait(args[1:])
	case "logs":
		return cmdSandboxJobLogs(args[1:])
	case "artifact":
		return cmdSandboxJobArtifact(args[1:])
	case "report":
		return cmdSandboxJobReport(args[1:])
	case "compare":
		return cmdSandboxJobCompare(args[1:])
	case "debug":
		return cmdSandboxJobDebug(args[1:])
	case "patch":
		return cmdSandboxJobPatch(args[1:])
	case "secret":
		return cmdSandboxJobSecret(args[1:])
	case "definition":
		return cmdSandboxJobSaved(args[1:])
	case "trigger":
		return cmdSandboxJobTrigger(args[1:])
	case "get", "cancel":
		return cmdSandboxJobControl(args[0], args[1:])
	default:
		return unknownSubcommandChoices(os.Stderr, command, parent, args[0])
	}
}

func cmdSandboxJobRun(args []string) int {
	fs := newFlagSet("sandbox job run", flag.ContinueOnError)
	var req api.CreateSandboxJobRequest
	check := fs.Bool("check", false, "validate the job without uploading or starting it")
	file := fs.String("file", "", "versioned sandbox job JSON definition")
	source := fs.String("source", "", "package a local working tree or directory")
	fs.StringVar(&req.SnapshotID, "snapshot", "", "use an existing workspace snapshot")
	fs.StringVar(&req.Template, "template", "", "run in a named sandbox template build")
	fs.BoolVar(&req.Docker, "docker", false, "start a Docker Engine in the job's sandbox before the command (at least 1024 MB)")
	fs.Func("registry-credentials", "with --docker: docker pull with the project's stored registry credentials, brokered: PROJECT=REGISTRY[,REGISTRY]", func(raw string) error {
		creds, err := sandboxRegistryCredentialsFlag(raw)
		req.RegistryCredentials = creds
		return err
	})
	network := fs.String("network", "", "egress mode (none, registries or web)")
	var allowDomains, denyDomains, secrets stringList
	fs.Var(&secrets, "secret", "bind ENV=PROJECT/ENVIRONMENT/KEY (repeatable)")
	fs.Var(&allowDomains, "allow-domain", "allow this domain and its subdomains in web mode (repeatable)")
	fs.Var(&denyDomains, "deny-domain", "deny this domain and its subdomains in web mode (repeatable)")
	fs.StringVar(&req.Repository, "repo", "", "connected GitHub repository")
	fs.StringVar(&req.Ref, "ref", "", "branch, tag or commit")
	fs.Int64Var(&req.InstallationID, "install-id", 0, "GitHub App installation ID")
	fs.StringVar(&req.Artifact, "artifact", "", "save this report directory relative to the checkout")
	out := fs.String("out", "", "download the report into a new local directory")
	key := fs.String("key", "", "idempotency key to reuse on submission retry")
	detach := fs.Bool("detach", false, "return the job ID immediately")
	timeout := fs.Duration("timeout", 0, "command timeout, within the plan")
	separator := slices.Index(args, "--")
	if separator < 0 && sandboxJobHelp(args) {
		PrintUsage(os.Stdout, sandboxJobRunUsage, "sandbox-jobs")
		return 0
	}
	flags := args
	if separator >= 0 {
		flags = args[:separator]
	}
	if fs.Parse(flags) != nil || fs.NArg() != 0 {
		PrintUsage(os.Stderr, sandboxJobRunUsage, "sandbox-jobs")
		return 1
	}
	var fromFile bool
	var jobFlag string
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "file":
			fromFile = true
		case "check", "detach", "out", "key":
		default:
			if jobFlag == "" {
				jobFlag = f.Name
			}
		}
	})
	if fromFile {
		if *file == "" {
			return printErr("Invalid sandbox job definition", errors.New("give a path with --file"))
		}
		if jobFlag != "" {
			return printErr("Invalid sandbox job definition", fmt.Errorf("--file cannot be combined with --%s", jobFlag))
		}
		if separator >= 0 {
			return printErr("Invalid sandbox job definition", errors.New("put the command in the file when using --file"))
		}
		definition, err := readSandboxJobDefinition(*file)
		if err != nil {
			return printErr("Invalid sandbox job definition", err)
		}
		req, *source = definition.CreateSandboxJobRequest, definition.Source
	} else {
		if separator < 0 {
			PrintUsage(os.Stderr, sandboxJobRunUsage, "sandbox-jobs")
			return 1
		}
		if code := setSandboxJobRunFlags(&req, args[separator+1:], secrets, *network, allowDomains, denyDomains, *timeout); code != 0 {
			return code
		}
	}
	if *source != "" {
		if req.SnapshotID != "" || req.SandboxCheckoutRequest != (api.SandboxCheckoutRequest{}) {
			if fromFile {
				return printErr("Invalid sandbox job source", errors.New("source, snapshot_id, and repository are mutually exclusive"))
			}
			return printErr("Invalid sandbox job source", errors.New("--source, --snapshot, and --repo are mutually exclusive"))
		}
		if prob := req.ValidateCommand(); prob != nil {
			return printErr("Invalid sandbox job", prob)
		}
	} else if prob := req.Validate(); prob != nil {
		return printErr("Invalid sandbox job", prob)
	}
	recoverLocalSubmission := *key != ""
	if !*check && *key == "" {
		*key = uuid.NewString()
	}
	if *key != "" && !api.ValidSandboxJobKey(*key) {
		return printErr("Invalid job key", errors.New("give up to 128 printable ASCII characters without spaces"))
	}
	if *out != "" && (*detach || req.Artifact == "") {
		return printErr("Invalid job output", errors.New("--out requires --artifact and a foreground job"))
	}
	var target *sandboxArchiveDestination
	if *out != "" && !*check {
		var err error
		target, err = openSandboxArchiveDestination(*out)
		if err != nil {
			return printErr("Could not open the job artifact destination", err)
		}
		defer func() { _ = target.parent.Close() }()
	}
	client, err := authedClientWithDeployTimeout(api.SandboxSourceUploadTimeout)
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *check {
		return checkSandboxJob(ctx, client, *source, req)
	}
	var job api.SandboxJob
	if *source != "" {
		job, err = submitSandboxJobWithLocalSource(ctx, client, *source, *key, req, recoverLocalSubmission)
		var sourceErr sandboxSourcePreparationError
		if errors.As(err, &sourceErr) {
			return printErr("Could not prepare the local sandbox source", sourceErr)
		}
	} else {
		job, err = client.CreateSandboxJob(ctx, *key, req)
	}
	return completeSandboxJobSubmission(ctx, client, job, *key, *detach, target, err)
}

func setSandboxJobRunFlags(req *api.CreateSandboxJobRequest, command, secrets []string, network string, allowDomains, denyDomains []string, timeout time.Duration) int {
	req.Command = command
	refs, err := sandboxJobSecretRefs(secrets)
	if err != nil {
		return printErr("Invalid sandbox job secret", err)
	}
	req.Secrets = append(req.Secrets, refs...)
	if len(allowDomains)+len(denyDomains) > 0 && network != api.SandboxNetworkWeb {
		return printErr("Invalid sandbox job network", errors.New("--allow-domain and --deny-domain require --network web"))
	}
	switch network {
	case "":
	case api.SandboxNetworkNone, api.SandboxNetworkRegistries, api.SandboxNetworkWeb:
		req.Network = &api.SandboxNetwork{Mode: network, Allow: allowDomains, Deny: denyDomains}
	default:
		return printErr("Invalid sandbox job network", errors.New("--network must be none, registries or web"))
	}
	if timeout < 0 || timeout%time.Second != 0 {
		return printErr("Invalid job timeout", errors.New("give a whole number of seconds"))
	}
	req.TimeoutSeconds = int(timeout / time.Second)
	return 0
}

func sandboxJobSecretRefs(items []string) ([]api.SandboxJobSecretRef, error) {
	var refs []api.SandboxJobSecretRef
	for _, item := range items {
		env, ref, ok := strings.Cut(item, "=")
		if !ok {
			return nil, errors.New("give --secret as ENV=PROJECT/ENVIRONMENT/KEY[@HOST[,HOST]]")
		}
		secret := api.SandboxJobSecretRef{Env: env, Reference: ref}
		// ADR-20261208174206 §8: @hosts brokers the secret; the command sees
		// a placeholder, swapped for the value only on requests to hosts.
		if ref, hosts, brokered := strings.Cut(ref, "@"); brokered {
			if hosts = strings.TrimSpace(hosts); hosts == "" {
				return nil, errors.New("give the brokered secret's hosts after @, e.g. GITHUB_TOKEN=app/ci/GITHUB_TOKEN@api.github.com")
			}
			secret.Reference = ref
			secret.Broker = &api.SandboxJobSecretBroker{Hosts: splitHosts(hosts)}
		}
		refs = append(refs, secret)
	}
	return refs, nil
}

func cmdSandboxJobList(args []string) int {
	const usage = "usage: gregale sandbox job list [--repo OWNER/REPO] [--state STATE] [--before ID] [--limit N]"
	fs := newFlagSet("sandbox job list", flag.ContinueOnError)
	var p api.SandboxJobListParams
	fs.StringVar(&p.Repository, "repo", "", "filter by connected GitHub repository")
	fs.StringVar(&p.State, "state", "", "filter by job state")
	fs.StringVar(&p.Before, "before", "", "page backwards from this job ID")
	fs.IntVar(&p.Limit, "limit", 50, "maximum jobs in the page")
	if sandboxJobHelp(args) {
		PrintUsage(os.Stdout, usage, "sandbox-jobs")
		return 0
	}
	if fs.Parse(args) != nil || rejectUnexpectedFlagArgs(fs) {
		return 1
	}
	if p.Limit < 1 {
		return printErr("Invalid job page size", fmt.Errorf("limit must be between 1 and %d", api.AgentListPageMax))
	}
	if prob := p.Validate(); prob != nil {
		return printErr("Invalid sandbox job filter", prob)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	page, err := client.ListSandboxJobs(ctx, p)
	if err != nil {
		return printErr("Could not list sandbox jobs", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(page))
	}
	if len(page.Items) == 0 {
		_, _ = fmt.Fprintln(osStdout, "No matching sandbox jobs.")
		return 0
	}
	table := tabwriter.NewWriter(osStdout, 0, 2, 2, ' ', 0)
	_, _ = fmt.Fprintln(table, "ID\tSTATE\tSOURCE\tREVISION\tCREATED")
	for _, job := range page.Items {
		source, revision := job.Repository, "-"
		if job.SourceSnapshot != nil {
			source = "Snapshot"
			sha := job.SourceSnapshot.SHA256
			revision = sha[:min(len(sha), 12)]
		} else if job.Checkout != nil && job.Checkout.CommitSHA != "" {
			sha := job.Checkout.CommitSHA
			revision = sha[:min(len(sha), 12)]
		}
		_, _ = fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\n", job.ID, job.State, source, revision, job.CreatedAt.UTC().Format(time.RFC3339))
	}
	if err := table.Flush(); err != nil {
		return printErr("Could not write sandbox jobs", err)
	}
	if page.NextBefore != "" {
		_, _ = fmt.Fprintf(osStderr, "Next page: add --before %s to the same list command.\n", page.NextBefore)
	}
	return 0
}

func cmdSandboxJobRerun(args []string) int {
	const usage = "usage: gregale sandbox job retry <id> [--key KEY] [--detach] [--from-session ID --workdir PATH [--secret ENV=PROJECT/ENVIRONMENT/KEY]]"
	fs := newFlagSet("sandbox job rerun", flag.ContinueOnError)
	key := fs.String("key", "", "reuse this key when retrying the same rerun request")
	detach := fs.Bool("detach", false, "return the job ID immediately")
	source := fs.String("from-session", "", "capture edited source from this sandbox session")
	workdir := fs.String("workdir", "", "workspace directory to capture with --from-session")
	var secrets stringList
	fs.Var(&secrets, "secret", "explicit credential for a rerun from a session (repeatable)")
	if sandboxJobHelp(args) {
		PrintUsage(os.Stdout, usage, "sandbox-jobs")
		return 0
	}
	flags, ids := splitArgsForFlags(args, "detach")
	if fs.Parse(flags) != nil || rejectUnexpectedFlagArgs(fs) || len(ids) != 1 {
		PrintUsage(os.Stderr, usage, "sandbox-jobs")
		return 1
	}
	id, err := uuid.Parse(ids[0])
	if err != nil {
		return printErr("Invalid sandbox job ID", err)
	}
	if *key == "" {
		*key = uuid.NewString()
	}
	if !api.ValidSandboxJobKey(*key) {
		return printErr("Invalid job key", errors.New("give up to 128 printable ASCII characters without spaces"))
	}
	var workspace *api.SandboxJobWorkspaceRerunRequest
	if flagSet(fs, "from-session") || flagSet(fs, "workdir") || len(secrets) > 0 {
		refs, err := sandboxJobSecretRefs(secrets)
		if err != nil {
			return printErr("Invalid sandbox job secret", err)
		}
		if *source == "" || *workdir == "" {
			return printErr("Invalid workspace rerun", errors.New("--from-session and --workdir are required together"))
		}
		workspace = &api.SandboxJobWorkspaceRerunRequest{
			SandboxJobWorkspaceSource: api.SandboxJobWorkspaceSource{SandboxID: *source, Workdir: *workdir},
			Secrets:                   refs,
		}
		if prob := workspace.Normalize(); prob != nil {
			return printErr("Invalid workspace rerun", prob)
		}
	}
	var captureTimeout time.Duration
	if workspace != nil {
		captureTimeout = api.SandboxWorkspaceCaptureTimeout
	}
	client, err := authedClientWithDeployTimeout(captureTimeout)
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var job api.SandboxJob
	if workspace != nil {
		job, err = client.RerunSandboxJobFromWorkspace(ctx, id.String(), *key, *workspace)
	} else {
		job, err = client.RerunSandboxJob(ctx, id.String(), *key)
	}
	return completeSandboxJobSubmission(ctx, client, job, *key, *detach, nil, err)
}

func completeSandboxJobSubmission(ctx context.Context, client *Client, job api.SandboxJob, key string, detach bool, target *sandboxArchiveDestination, err error) int {
	if err != nil {
		_, _ = fmt.Fprintf(osStderr, "Retry the same submission with --key %s to recover its job ID.\n", key)
		return printErr("Could not submit the sandbox job", err)
	}
	if detach {
		return printSandboxJob(job, "")
	}
	return collectSandboxJobResult(ctx, client, job, target)
}

func cmdSandboxJobWait(args []string) int {
	const usage = "usage: gregale sandbox job wait <id> [--out PATH]"
	if sandboxJobHelp(args) {
		PrintUsage(os.Stdout, usage, "sandbox-jobs")
		return 0
	}
	fs := newFlagSet("sandbox job wait", flag.ContinueOnError)
	out := fs.String("out", "", "download the report into a new local directory")
	flags, ids := splitArgsForFlags(args)
	if fs.Parse(flags) != nil || rejectUnexpectedFlagArgs(fs) || len(ids) != 1 {
		PrintUsage(os.Stderr, usage, "sandbox-jobs")
		return 1
	}
	id, err := uuid.Parse(ids[0])
	if err != nil {
		return printErr("Invalid sandbox job ID", err)
	}
	var target *sandboxArchiveDestination
	if *out != "" {
		target, err = openSandboxArchiveDestination(*out)
		if err != nil {
			return printErr("Could not open the job artifact destination", err)
		}
		defer func() { _ = target.parent.Close() }()
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	job, err := client.GetSandboxJob(ctx, id.String())
	if err != nil {
		return printErr("Could not read the sandbox job", err)
	}
	return collectSandboxJobResult(ctx, client, job, target)
}

func collectSandboxJobResult(ctx context.Context, client *Client, job api.SandboxJob, target *sandboxArchiveDestination) int {
	_, _ = fmt.Fprintf(osStderr, "Sandbox job %s. Use gregale sandbox job wait %s to reconnect.\n", job.ID, job.ID)
	var err error
	if !jsonOutput {
		var lastPhase string
		reportPhase := func(phase string) {
			if phase != "" && phase != lastPhase {
				_, _ = fmt.Fprintln(osStderr, sandboxJobPhaseLabel(phase))
				lastPhase = phase
			}
		}
		reportPhase(job.Phase)
		if err := followSandboxJobLogs(ctx, client, job.ID, api.SandboxJobLogs{}, true, reportPhase); err != nil {
			return printErr("Could not follow the sandbox job", err)
		}
		job, err = client.GetSandboxJob(ctx, job.ID)
	} else {
		job, err = client.WaitSandboxJob(ctx, job)
	}
	if err != nil {
		return printErr("Could not read the sandbox job result", err)
	}
	var artifactPath string
	var downloadErr error
	if target != nil {
		downloadErr = target.download(ctx, client, job.Archive)
		if downloadErr == nil {
			artifactPath = target.path
		}
	}
	if output := printSandboxJob(job, artifactPath); output != 0 {
		return output
	}
	exitCode := sandboxJobExitCode(job)
	if downloadErr != nil {
		downloadCode := printErr("Could not save the sandbox job artifact", downloadErr)
		if exitCode == 0 {
			return downloadCode
		}
	}
	return exitCode
}

func cmdSandboxJobControl(action string, args []string) int {
	if len(args) != 1 || sandboxJobHelp(args) {
		PrintUsage(os.Stderr, "usage: gregale sandbox job "+action+" <id>", "sandbox-jobs")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var job api.SandboxJob
	if action == "cancel" {
		job, err = client.CancelSandboxJob(ctx, args[0])
	} else {
		job, err = client.GetSandboxJob(ctx, args[0])
	}
	if err != nil {
		return printErr("Could not "+action+" the sandbox job", err)
	}
	return printSandboxJob(job, "")
}

func cmdSandboxJobArtifact(args []string) int {
	const usage = "usage: gregale sandbox job artifact get <id> [--out PATH | --list [--offset N] [--limit N]]"
	if sandboxJobHelp(args) {
		PrintUsage(os.Stdout, usage, "sandbox-jobs")
		return 0
	}
	fs := newFlagSet("sandbox job artifact", flag.ContinueOnError)
	out := fs.String("out", "", "download into this new local directory")
	list := fs.Bool("list", false, "list the files in the saved artifact")
	offset := fs.Int("offset", 0, "file offset for --list")
	limit := fs.Int("limit", workspacearchive.DefaultFilePageLimit, "maximum files to list")
	flags, ids := splitArgsForFlags(args, "list")
	if fs.Parse(flags) != nil || rejectUnexpectedFlagArgs(fs) || len(ids) != 1 {
		PrintUsage(os.Stderr, usage, "sandbox-jobs")
		return 1
	}
	if !*list && (flagSet(fs, "offset") || flagSet(fs, "limit")) {
		return printErr("Invalid artifact listing options", errors.New("--offset and --limit require --list"))
	}
	if *list {
		if flagSet(fs, "out") {
			return printErr("Invalid artifact listing options", errors.New("--list and --out are mutually exclusive"))
		}
		if *offset < 0 || *offset > api.SandboxArchiveEntriesMax || *limit < 1 || *limit > workspacearchive.MaxFilePageLimit {
			return printErr("Invalid artifact listing options", errors.New("provide a file offset from 0 to 1000000 and a limit from 1 to 100"))
		}
	}
	var target *sandboxArchiveDestination
	if *out != "" {
		var err error
		target, err = openSandboxArchiveDestination(*out)
		if err != nil {
			return printErr("Could not open the job artifact destination", err)
		}
		defer func() { _ = target.parent.Close() }()
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	job, err := client.GetSandboxJob(ctx, ids[0])
	if err != nil {
		return printErr("Could not read the sandbox job", err)
	}
	if job.Archive == nil {
		return printErr("No archive is available", errors.New("check the sandbox job state and whether an artifact directory was requested"))
	}
	if target != nil {
		if err := target.download(ctx, client, job.Archive); err != nil {
			return printErr("Could not save the sandbox job artifact", err)
		}
		snap := job.Archive
		var entries *int64
		if !snap.EntriesUnknown {
			entries = &snap.Entries
		}
		return printDirectoryTransfer("Saved", target.path, snap.Bytes, entries, snap.SHA256)
	}
	link, err := sandboxArchiveLink(ctx, client, job.Archive)
	if err != nil {
		return printErr("Could not issue the job archive link", err)
	}
	if *list {
		return listSandboxJobArtifactFiles(ctx, client, link, job.ID, *offset, *limit)
	}
	link.URL = client.BaseURL() + link.URL
	if jsonOutput {
		return jsonOut(writeJSON(link))
	}
	_, _ = fmt.Fprintln(osStdout, link.URL)
	return 0
}

func cmdSandboxJobLogs(args []string) int {
	fs := newFlagSet("sandbox job logs", flag.ContinueOnError)
	follow := fs.Bool("follow", false, "wait for the job and stream new output")
	var cursor api.SandboxJobLogs
	fs.Int64Var(&cursor.StdoutOffset, "stdout-offset", 0, "read stdout from this byte offset")
	fs.Int64Var(&cursor.StderrOffset, "stderr-offset", 0, "read stderr from this byte offset")
	flags, positional := splitArgsForFlags(args, "follow")
	if fs.Parse(flags) != nil || rejectUnexpectedFlagArgs(fs) || len(positional) != 1 || cursor.StdoutOffset < 0 || cursor.StderrOffset < 0 {
		PrintUsage(os.Stderr, "usage: gregale sandbox job logs <id> [--follow] [--stdout-offset N] [--stderr-offset N]", "sandbox-jobs")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := followSandboxJobLogs(ctx, client, positional[0], cursor, *follow, nil); err != nil {
		return printErr("Could not read sandbox job logs", err)
	}
	return 0
}

func followSandboxJobLogs(ctx context.Context, client *Client, id string, cursor api.SandboxJobLogs, follow bool, reportPhase func(string)) error {
	for {
		page, err := client.ReadSandboxJobLogs(ctx, id, cursor.StdoutOffset, cursor.StderrOffset)
		if err != nil {
			return err
		}
		hasOutput := len(page.Stdout)+len(page.Stderr) > 0
		if len(page.Stdout) > 0 && page.StdoutOffset <= cursor.StdoutOffset ||
			len(page.Stderr) > 0 && page.StderrOffset <= cursor.StderrOffset {
			return errors.New("the job returned output without advancing its log cursor")
		}
		if jsonOutput && (!follow || hasOutput || page.Done || page.Truncated && !cursor.Truncated) {
			if err := writeJSON(page); err != nil {
				return err
			}
		} else if !jsonOutput {
			if reportPhase != nil {
				reportPhase(page.Phase)
			}
			if _, err := osStdout.Write(page.Stdout); err != nil {
				return err
			}
			if _, err := osStderr.Write(page.Stderr); err != nil {
				return err
			}
			if page.Truncated && !cursor.Truncated {
				_, _ = fmt.Fprintln(osStderr, "The sandbox job log retention limit was reached.")
			}
		}
		cursor = page
		if page.Done || !follow && (jsonOutput || !hasOutput) {
			return nil
		}
		if !hasOutput {
			if err := waitSandboxJobPoll(ctx); err != nil {
				return err
			}
		}
	}
}

func waitSandboxJobPoll(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(time.Second):
		return nil
	}
}

func printSandboxJob(job api.SandboxJob, artifactPath string) int {
	if jsonOutput {
		return jsonOut(writeJSON(struct {
			api.SandboxJob
			ArtifactPath string `json:"artifact_path,omitempty"`
		}{job, artifactPath}))
	}
	_, _ = fmt.Fprintf(osStdout, "%s  %s", job.ID, job.State)
	if job.Repository != "" {
		_, _ = fmt.Fprintf(osStdout, "  %s", job.Repository)
	}
	_, _ = fmt.Fprintln(osStdout)
	if job.SourceSnapshot != nil {
		_, _ = fmt.Fprintf(osStdout, "Source snapshot %s (SHA-256 %s)\n", job.SourceSnapshot.ID, job.SourceSnapshot.SHA256)
	}
	if job.Template != "" {
		_, _ = fmt.Fprintf(osStdout, "Template %s (build %s)\n", job.Template, job.TemplateBuildID)
	}
	if job.Docker {
		_, _ = fmt.Fprintln(osStdout, "Docker Engine on")
	}
	if job.Network != nil {
		printSandboxJobNetwork(*job.Network)
	}
	for _, binding := range job.Secrets {
		_, _ = fmt.Fprintf(osStdout, "Secret %s from %s", binding.Env, binding.Reference)
		if binding.Version > 0 {
			_, _ = fmt.Fprintf(osStdout, " (version %d)", binding.Version)
		}
		_, _ = fmt.Fprintln(osStdout)
	}
	if job.RerunOf != "" {
		_, _ = fmt.Fprintf(osStdout, "Rerun of %s\n", job.RerunOf)
	}
	if job.Checkout != nil {
		_, _ = fmt.Fprintf(osStdout, "Commit %s\n", job.Checkout.CommitSHA)
	}
	if job.ExitCode != nil {
		_, _ = fmt.Fprintf(osStdout, "Exit code %d\n", *job.ExitCode)
	}
	if len(job.Timeline) != 0 {
		printSandboxJobTimeline(job.Timeline)
	}
	if failure := job.Failure; failure != nil {
		_, _ = fmt.Fprintf(osStderr, "Failed phase  %s (%s)\n%s\nNext step  %s\n",
			sandboxJobPhaseLabel(failure.Phase), failure.Code, failure.Message, failure.NextAction)
	} else if job.Problem != nil {
		_, _ = fmt.Fprintln(osStderr, job.Problem.Detail)
	}
	if artifactPath != "" {
		_, _ = fmt.Fprintf(osStdout, "Saved artifact to %s\n", artifactPath)
	} else if job.Archive != nil {
		_, _ = fmt.Fprintf(osStdout, "Download with gregale sandbox job artifact get %s --out PATH\n", job.ID)
	}
	return 0
}

func printSandboxJobNetwork(network api.SandboxNetwork) {
	_, _ = fmt.Fprintf(osStdout, "Network %s\n", network.Mode)
	if len(network.Allow) != 0 {
		_, _ = fmt.Fprintf(osStdout, "Allowed domains %s\n", strings.Join(network.Allow, ", "))
	}
	if len(network.Deny) != 0 {
		_, _ = fmt.Fprintf(osStdout, "Denied domains %s\n", strings.Join(network.Deny, ", "))
	}
	if network.EgressProxy != "" {
		_, _ = fmt.Fprintf(osStdout, "Egress proxy %s\n", network.EgressProxy)
	}
}

func printSandboxJobTimeline(timeline []api.SandboxJobPhase) {
	_, _ = fmt.Fprintln(osStdout, "Job timeline")
	for _, phase := range timeline {
		label := sandboxJobPhaseLabel(phase.Name)
		if phase.FinishedAt == nil {
			_, _ = fmt.Fprintf(osStdout, "  %s  in progress\n", label)
			continue
		}
		elapsed := phase.FinishedAt.Sub(phase.StartedAt).Round(time.Millisecond)
		_, _ = fmt.Fprintf(osStdout, "  %s  %s  %s\n", label, phase.Outcome, elapsed)
	}
}

func sandboxJobPhaseLabel(phase string) string {
	switch phase {
	case api.SandboxJobPhaseProvisioning:
		return "Provisioning sandbox"
	case api.SandboxJobPhasePreparingSource:
		return "Preparing source"
	case api.SandboxJobPhaseCommand:
		return "Running command"
	case api.SandboxJobPhaseSavingReport:
		return "Saving report"
	case api.SandboxJobPhaseCleanup:
		return "Closing sandbox"
	default:
		return phase
	}
}

func sandboxJobExitCode(job api.SandboxJob) int {
	if job.State == api.SandboxJobSucceeded {
		return 0
	}
	if job.State == api.SandboxJobCancelled {
		return 130
	}
	if job.ExitCode == nil || *job.ExitCode == 0 && job.Signal == 0 {
		return 1
	}
	return sandboxCommandExitCode(*job.ExitCode, job.Signal, false)
}

func sandboxJobHelp(args []string) bool {
	return len(args) == 1 && (args[0] == "--help" || args[0] == "-h")
}
