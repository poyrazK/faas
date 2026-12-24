package main

// Provider-neutral node adoption. A provider creates a machine; this command
// turns that machine into a manifest-declared Gregale compute node without
// editing the repository or teaching the CLI about GCP, Hetzner, OVH, or any
// other infrastructure API.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/manifest"
	"github.com/onebox-faas/faas/pkg/nodeclaim"
	"github.com/onebox-faas/faas/pkg/nodejoin"
	"github.com/onebox-faas/faas/pkg/pki"
	"github.com/onebox-faas/faas/pkg/releaseinstall"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storage"
	"gopkg.in/yaml.v3"
)

type deployJoinOptions struct {
	ManifestFile            string
	Node                    string
	SSHHost                 string
	SSHUser                 string
	SSHPort                 int
	SSHHostKeySHA256        string
	SSHKey                  string
	SSHKnownHostsSource     string
	FleetBundleFile         string
	FleetBundleSignature    string
	FleetBundleVerified     bool
	FleetReplayState        string
	SSHKnownHostsFile       string
	ReleaseTarball          string
	ReleaseGitSHA           string
	BootstrapBinary         string
	CosignBinary            string
	PKISource               string
	SignKeySource           string
	VerifyKeySource         string
	ComputeDBEnvSource      string
	ComputeDBRolesSource    string
	StorageEnvSource        string
	ImagedStorageEnvSource  string
	StorageGrants           bool
	RuntimeBasesEnvSource   string
	StorageDevice           string
	FormatStorage           bool
	BoxAgeKeySource         string
	FleetAgeKeySource       string
	FleetAgeRecipientSource string
	RcloneEnvelope          string
	ArchiveEnvelope         string
	ArtifactDir             string
	AnsibleVarsFile         string
	RepoRoot                string
	PostgresOverlapNodes    int
	RolloutPhase            string
	// ConvergeRoles names the compute roles a stale contract converges on a
	// managed host (ADR-20261115120000); empty converges every role.
	ConvergeRoles []string
	// RoleRecordFile is the compute role-hash record node_join writes beside
	// the contract after a successful convergence.
	RoleRecordFile     string
	SkipFleetPreflight bool
	Resume             bool
	Timeout            time.Duration
	LeaseTTL           time.Duration
	DryRun             bool
	Yes                bool
	JSON               bool
}

type deployJoinReport struct {
	Node           string       `json:"node"`
	DatabaseNode   string       `json:"database_node"`
	SSHHost        string       `json:"ssh_host"`
	ManifestFile   string       `json:"manifest_file"`
	ReleaseGitSHA  string       `json:"release_git_sha"`
	FleetPreflight bool         `json:"fleet_preflight"`
	Prepared       bool         `json:"prepared"`
	DynamicScale   bool         `json:"dynamic_scale"`
	Applied        bool         `json:"applied"`
	Steps          []string     `json:"steps"`
	Timings        []joinTiming `json:"timings,omitempty"`
	// RolesConverged is true when an --activate-prepared run found the node's
	// bootstrap contract stale and converged roles before the drain instead
	// of starting at the prepared marker (ADR-20261025095348).
	RolesConverged bool `json:"roles_converged,omitempty"`
}

type joinTiming struct {
	Phase      string `json:"phase"`
	DurationMS int64  `json:"duration_ms"`
}

const (
	joinRolloutFull     = "full"
	joinRolloutPrepare  = "prepare"
	joinRolloutActivate = "activate"
)

var nodeJoinStoreOpener = openNodeJoinStore

var joinControlPlaneVerifier = verifyAndActivateJoinedNode
var joinControlPlaneDeactivator = deactivateJoinedNode

func openNodeJoinStore() (nodejoin.Store, func(), error) {
	pool, err := openPgPoolFromEnv(context.Background())
	if err != nil {
		return nil, func() {}, fmt.Errorf("gregalectl deploy join-node: %w", err)
	}
	return nodejoin.NewPGStore(pool), pool.Close, nil
}

// ansiblePlaybookRunner is a process seam for CLI tests. The production path
// streams Ansible's output so the operator sees exactly which phase failed.
var ansiblePlaybookRunner = defaultAnsiblePlaybookRunner

// joinBootstrapContractProbe reports whether node last converged to the
// bootstrap contract want. Activation of a prepared rollout uses it to choose
// between starting at the prepared marker and converging roles first. It is a
// seam for CLI tests.
var joinBootstrapContractProbe = probeJoinBootstrapContract

func probeJoinBootstrapContract(ctx context.Context, ansibleDir string, common []string, node, want, tempRoot string) (bool, error) {
	out := filepath.Join(tempRoot, "bootstrap-contract.probe")
	args := append(append([]string{}, common...), "--limit", node, "-e", "faas_join_contract_probe_out="+out, filepath.Join(ansibleDir, "node_join_contract_probe.yml"))
	if err := ansiblePlaybookRunner(ctx, ansibleDir, args); err != nil {
		return false, fmt.Errorf("probe managed-host bootstrap contract: %w", err)
	}
	body, err := os.ReadFile(out)
	if err != nil {
		return false, fmt.Errorf("read managed-host bootstrap contract probe: %w", err)
	}
	return strings.TrimSpace(string(body)) == want, nil
}

// joinReleaseBundleRegistrar is a seam for CLI tests. Production joins
// register the signed bundle metadata before Ansible can install it, so the
// host-side release installer can stamp applied_at without racing a missing
// release_bundles row.
var joinReleaseBundleRegistrar = registerJoinReleaseBundle

// joinPrivateAddressLookup is a DNS seam for CLI tests. Production skip mode
// resolves the manifest's stable private names without contacting fleet peers.
var joinPrivateAddressLookup = net.DefaultResolver.LookupIP

func defaultAnsiblePlaybookRunner(ctx context.Context, workingDir string, args []string) error {
	cmd := exec.CommandContext(ctx, "ansible-playbook", args...)
	cmd.Dir = workingDir
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func cmdDeployJoinNode(args []string) int {
	fs := flag.NewFlagSet("deploy join-node", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	manifestFile := fs.String("manifest-file", "", "signed split-box manifest declaring the host or dynamic-compute policy (required)")
	node := fs.String("node", "", "static or policy-authorized compute host name to adopt (required)")
	sshHost := fs.String("ssh-host", "", "SSH address of the already-created machine (required; provider boundary)")
	sshUser := fs.String("ssh-user", "", "SSH user for the adopted machine (default: root without --fleet-bundle-file)")
	sshPort := fs.Int("ssh-port", 0, "SSH port for the adopted machine (default: 22 without --fleet-bundle-file)")
	sshHostKey := fs.String("ssh-host-key-sha256", "", "expected OpenSSH SHA256 host-key fingerprint")
	sshKey := fs.String("ssh-key", "", "optional SSH private key used by Ansible")
	sshKnownHosts := fs.String("ssh-known-hosts-file", "", "operator-verified known_hosts file covering the complete manifest fleet")
	fleetBundleFile := fs.String("fleet-bundle-file", "", "signed FleetEnrollmentBundle YAML/JSON authorization")
	fleetBundleSignature := fs.String("fleet-bundle-signature", "", "detached cosign signature for --fleet-bundle-file")
	fleetReplayState := fs.String("fleet-replay-state", "", "durable single-use enrollment state directory (required with --fleet-bundle-file for apply)")
	releaseTarball := fs.String("release-tarball", "", "signed release.tar.gz (required for apply)")
	releaseGitSHA := fs.String("release-git-sha", "", "optional signed release SHA override when the manifest still points at the prior release")
	bootstrapBinary := fs.String("bootstrap-binary", "", "Linux/amd64 gregalectl used before the release is installed (required for apply)")
	cosignBinary := fs.String("cosign-binary", "", "cosign verifier binary staged on the adopted host (required for apply)")
	pkiSource := fs.String("pki-dir", "", "compute trust-bundle directory containing ca/ca.crt and the compute-only leaves (required for apply)")
	signKey := fs.String("sign-key", "", "image-signing private key (required for apply)")
	verifyKey := fs.String("verify-key", "", "image-signing public key (required for apply)")
	computeDBEnv := fs.String("compute-db-env", "", "root-only compute-db.env source (required for apply)")
	computeDBRoles := fs.String("compute-db-roles", "", "optional per-daemon compute database logins, <unit>=<dsn> lines (artifact-dir convention: compute-db-roles.env)")
	storageEnv := fs.String("storage-env", "", "shared remote storage.env source (required for multi-box apply)")
	imagedStorageEnv := fs.String("imaged-storage-env", "", "imaged-only migration lifecycle credential source (required for multi-box apply)")
	storageGrants := fs.Bool("storage-grants", false, "the node reaches the shared store through secretd grants (ADR-20261117190000): accept S3 storage env files without an access key and set faas_storage_grants")
	runtimeBasesEnv := fs.String("runtime-bases-env", "", "release-bound digest-pinned runtime base refs (required for apply)")
	storageDevice := fs.String("storage-device", "", "optional fast-root block device (must be an absolute path; manifest host value is used when omitted)")
	formatStorage := fs.Bool("format-storage", false, "format an explicitly supplied blank storage device as XFS with reflink support")
	boxAgeKey := fs.String("box-age-key", "", "optional box-age identity source (artifact-dir convention: box-age-key)")
	fleetAgeKey := fs.String("fleet-age-key", "", "shared fleet.age identity (required for apply; artifact-dir convention: fleet.age)")
	fleetAgeRecipient := fs.String("fleet-age-recipient", "", "fleet.age.pub matching --fleet-age-key (required for apply)")
	rcloneEnvelope := fs.String("rclone-envelope", "", "optional encrypted rclone.conf envelope (artifact-dir convention: rclone.conf.age)")
	archiveEnvelope := fs.String("archive-creds-envelope", "", "optional encrypted archive credentials envelope (artifact-dir convention: archive-creds.json.age)")
	artifactDir := fs.String("artifact-dir", "", "directory containing the standard release, key, trust-bundle, and bootstrap assets")
	ansibleVars := fs.String("ansible-vars-file", "", "optional provider/overlay Ansible vars file")
	repoRoot := fs.String("repo-root", "", "path to the faas repository (default: inferred from gregalectl)")
	convergeRoles := fs.String("roles", "", "comma-separated compute roles a stale contract converges on a managed host (default: every role; ADR-20261115120000)")
	roleRecordFile := fs.String("role-record-file", "", "compute role hashes (scripts/ci/host_roles.py hashes --group compute_nodes) node_join records after a convergence")
	skipPreflight := fs.Bool("skip-fleet-preflight", false, "skip the complete-fleet preflight (only for a previously validated fleet)")
	prepareOnly := fs.Bool("prepare-only", false, "stage and verify an existing managed node without draining it")
	activatePrepared := fs.Bool("activate-prepared", false, "activate a release previously completed by --prepare-only")
	resume := fs.Bool("resume", false, "resume a failed or interrupted join job for this exact desired state")
	timeout := fs.Duration("timeout", 20*time.Minute, "maximum time allowed for the remote adoption")
	leaseTTL := fs.Duration("lease-ttl", 30*time.Minute, "database lease held by this join worker")
	dryRun := fs.Bool("dry-run", false, "validate and print the adoption plan without contacting the host")
	yes := fs.Bool("yes", false, "approve the remote adoption")
	jsonOut := fs.Bool("json", false, "emit structured JSON to stdout")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "gregalectl deploy join-node: unexpected positional argument")
		return 2
	}
	if *prepareOnly && *activatePrepared {
		fmt.Fprintln(os.Stderr, "gregalectl deploy join-node: --prepare-only and --activate-prepared are mutually exclusive")
		return 2
	}
	rolloutPhase := joinRolloutFull
	if *prepareOnly {
		rolloutPhase = joinRolloutPrepare
	} else if *activatePrepared {
		rolloutPhase = joinRolloutActivate
	}

	opts := deployJoinOptions{
		ManifestFile:            *manifestFile,
		Node:                    *node,
		SSHHost:                 *sshHost,
		SSHUser:                 *sshUser,
		SSHPort:                 *sshPort,
		SSHHostKeySHA256:        *sshHostKey,
		SSHKey:                  *sshKey,
		SSHKnownHostsSource:     *sshKnownHosts,
		FleetBundleFile:         *fleetBundleFile,
		FleetBundleSignature:    *fleetBundleSignature,
		FleetReplayState:        *fleetReplayState,
		ReleaseTarball:          *releaseTarball,
		ReleaseGitSHA:           *releaseGitSHA,
		BootstrapBinary:         *bootstrapBinary,
		CosignBinary:            *cosignBinary,
		PKISource:               *pkiSource,
		SignKeySource:           *signKey,
		VerifyKeySource:         *verifyKey,
		ComputeDBEnvSource:      *computeDBEnv,
		ComputeDBRolesSource:    *computeDBRoles,
		StorageEnvSource:        *storageEnv,
		ImagedStorageEnvSource:  *imagedStorageEnv,
		StorageGrants:           *storageGrants,
		RuntimeBasesEnvSource:   *runtimeBasesEnv,
		StorageDevice:           *storageDevice,
		FormatStorage:           *formatStorage,
		BoxAgeKeySource:         *boxAgeKey,
		FleetAgeKeySource:       *fleetAgeKey,
		FleetAgeRecipientSource: *fleetAgeRecipient,
		RcloneEnvelope:          *rcloneEnvelope,
		ArchiveEnvelope:         *archiveEnvelope,
		ArtifactDir:             *artifactDir,
		AnsibleVarsFile:         *ansibleVars,
		RepoRoot:                *repoRoot,
		PostgresOverlapNodes:    1,
		RolloutPhase:            rolloutPhase,
		ConvergeRoles:           splitJoinRoles(*convergeRoles),
		RoleRecordFile:          *roleRecordFile,
		SkipFleetPreflight:      *skipPreflight,
		Resume:                  *resume,
		Timeout:                 *timeout,
		LeaseTTL:                *leaseTTL,
		DryRun:                  *dryRun,
		Yes:                     *yes,
		JSON:                    *jsonOut || jsonOutput,
	}
	if opts.FleetBundleFile == "" {
		if opts.SSHUser == "" {
			opts.SSHUser = "root"
		}
		if opts.SSHPort == 0 {
			opts.SSHPort = 22
		}
	}
	if opts.RepoRoot == "" {
		opts.RepoRoot = defaultRepoRoot()
	}
	resolveJoinArtifacts(&opts)
	if err := resolveFleetBundleInputs(&opts); err != nil {
		fmt.Fprintf(os.Stderr, "gregalectl deploy join-node: %v\n", err)
		return 1
	}
	if !opts.DryRun && opts.Yes {
		if code, handled := maybeBootstrapReleaseCLIFromTarball(opts.ReleaseTarball, opts.ReleaseGitSHA); handled {
			return code
		}
	}

	report, err := deployJoinValidate(opts)
	if err != nil {
		fmt.Fprintf(os.Stderr, "gregalectl deploy join-node: %v\n", err)
		return 1
	}
	if opts.DryRun {
		return emitDeployJoinReport(report, false, opts.JSON)
	}
	if !opts.Yes {
		if opts.RolloutPhase == joinRolloutPrepare {
			fmt.Fprintln(os.Stderr, "gregalectl deploy join-node: this will stage and verify the release without draining the remote host")
		} else {
			fmt.Fprintln(os.Stderr, "gregalectl deploy join-node: this will bootstrap and start services on the remote host")
		}
		fmt.Fprintln(os.Stderr, "Re-run with --yes to proceed.")
		return 2
	}

	code, err := executeDeployJoin(opts, &report)
	if err != nil {
		fmt.Fprintf(os.Stderr, "gregalectl deploy join-node: %v\n", err)
		return code
	}
	if report.Applied {
		if err := markFleetBundleConsumed(opts); err != nil {
			fmt.Fprintf(os.Stderr, "gregalectl deploy join-node: %v\n", err)
			return 3
		}
	}
	return emitDeployJoinReport(report, report.Applied, opts.JSON)
}

// cmdDeployRollbackNode is the operator-safe rollback boundary for a join.
// It drains the control-plane row and records rolled_back, but deliberately
// leaves remote files and services untouched for forensics. A later
// `join-node --resume` can converge the same desired state again.
func cmdDeployRollbackNode(args []string) int {
	fs := flag.NewFlagSet("deploy rollback-node", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	node := fs.String("node", "", "manifest node whose join job should be rolled back (required)")
	leaseTTL := fs.Duration("lease-ttl", 5*time.Minute, "rollback coordination lease")
	yes := fs.Bool("yes", false, "confirm draining the node")
	jsonOut := fs.Bool("json", false, "emit structured JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 || *node == "" {
		fmt.Fprintln(os.Stderr, "gregalectl deploy rollback-node: --node is required")
		return 2
	}
	if *leaseTTL <= 0 {
		fmt.Fprintln(os.Stderr, "gregalectl deploy rollback-node: --lease-ttl must be positive")
		return 2
	}
	if !*yes {
		fmt.Fprintln(os.Stderr, "gregalectl deploy rollback-node: re-run with --yes to drain and mark the join rolled back")
		return 2
	}
	jobs, closeJobs, err := nodeJoinStoreOpener()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer closeJobs()
	job, err := jobs.Get(context.Background(), *node)
	if err != nil {
		fmt.Fprintf(os.Stderr, "gregalectl deploy rollback-node: %v\n", err)
		return 1
	}
	owner := fmt.Sprintf("gregalectl-rollback-%d-%d", os.Getpid(), time.Now().UnixNano())
	if _, err := jobs.AcquireLease(context.Background(), *node, owner, *leaseTTL); err != nil {
		fmt.Fprintf(os.Stderr, "gregalectl deploy rollback-node: acquire lease: %v\n", err)
		return 1
	}
	store, closeStore, err := computeNodesStoreOpener()
	if err != nil {
		_ = jobs.ReleaseLease(context.Background(), *node, owner)
		fmt.Fprintf(os.Stderr, "gregalectl deploy rollback-node: open control-plane state: %v\n", err)
		return 1
	}
	defer closeStore()
	row, err := store.ComputeNodeByName(context.Background(), job.DatabaseNode)
	if err != nil {
		_ = jobs.ReleaseLease(context.Background(), *node, owner)
		fmt.Fprintf(os.Stderr, "gregalectl deploy rollback-node: lookup row: %v\n", err)
		return 1
	}
	if err := store.SetComputeNodeActive(context.Background(), row.ID, false); err != nil {
		_ = jobs.ReleaseLease(context.Background(), *node, owner)
		fmt.Fprintf(os.Stderr, "gregalectl deploy rollback-node: drain row: %v\n", err)
		return 3
	}
	if err := jobs.MarkRolledBack(context.Background(), *node, owner, errors.New("operator requested rollback")); err != nil {
		_ = jobs.ReleaseLease(context.Background(), *node, owner)
		fmt.Fprintf(os.Stderr, "gregalectl deploy rollback-node: record rollback: %v\n", err)
		return 3
	}
	if *jsonOut || jsonOutput {
		jsonEmit(os.Stdout, map[string]any{"node": *node, "database_node": job.DatabaseNode, "phase": nodejoin.PhaseRolledBack, "active": false})
		return 0
	}
	_, _ = fmt.Fprintf(os.Stdout, "deploy rollback-node: node=%s database_node=%s phase=%s active=false\n", *node, job.DatabaseNode, nodejoin.PhaseRolledBack)
	return 0
}

func executeDeployJoin(opts deployJoinOptions, report *deployJoinReport) (int, error) {
	if opts.Timeout <= 0 {
		return 2, errors.New("--timeout must be positive")
	}
	if opts.LeaseTTL <= 0 {
		return 2, errors.New("--lease-ttl must be positive")
	}
	phase, err := normalizedJoinRolloutPhase(opts.RolloutPhase)
	if err != nil {
		return 2, err
	}
	opts.RolloutPhase = phase
	manifestHash, err := joinManifestHash(opts.ManifestFile)
	if err != nil {
		return 1, err
	}
	jobStore, closeJobStore, err := nodeJoinStoreOpener()
	if err != nil {
		return 1, err
	}
	defer closeJobStore()
	spec := nodejoin.Spec{NodeName: opts.Node, DatabaseNode: report.DatabaseNode, SSHHost: opts.SSHHost, ManifestHash: manifestHash, ReleaseGitSHA: report.ReleaseGitSHA}
	job, err := jobStore.CreateOrResume(context.Background(), spec, opts.Resume)
	if err != nil {
		return 1, fmt.Errorf("prepare durable join job: %w", err)
	}
	if phase == joinRolloutActivate && job.Phase != nodejoin.PhasePrepared {
		return 3, fmt.Errorf("activate prepared rollout: node %s is in phase %s, want %s; rerun --prepare-only first", opts.Node, job.Phase, nodejoin.PhasePrepared)
	}
	owner := fmt.Sprintf("gregalectl-%d-%d", os.Getpid(), time.Now().UnixNano())
	if _, err := jobStore.AcquireLease(context.Background(), opts.Node, owner, opts.LeaseTTL); err != nil {
		return 1, fmt.Errorf("acquire durable join lease: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), opts.Timeout)
	defer cancel()
	refreshDone := make(chan struct{})
	defer close(refreshDone)
	go refreshNodeJoinLease(ctx, jobStore, opts.Node, owner, opts.LeaseTTL, refreshDone)
	progress := func(phase nodejoin.Phase) error {
		return jobStore.UpdatePhase(ctx, opts.Node, owner, phase, "")
	}
	code, err := deployJoinApplyWithContext(ctx, &opts, report, progress)
	if err != nil {
		_ = jobStore.MarkFailed(context.Background(), opts.Node, owner, err)
		return code, err
	}
	if phase == joinRolloutPrepare {
		if err := jobStore.UpdatePhase(context.Background(), opts.Node, owner, nodejoin.PhasePrepared, ""); err != nil {
			return 3, fmt.Errorf("mark prepared: %w", err)
		}
		if err := jobStore.ReleaseLease(context.Background(), opts.Node, owner); err != nil {
			return 3, fmt.Errorf("release prepared join lease: %w", err)
		}
		report.Prepared = true
		return 0, nil
	}
	if err := jobStore.MarkComplete(context.Background(), opts.Node, owner); err != nil {
		return 3, fmt.Errorf("mark active: %w", err)
	}
	return 0, nil
}

func normalizedJoinRolloutPhase(phase string) (string, error) {
	phase = strings.TrimSpace(phase)
	if phase == "" {
		return joinRolloutFull, nil
	}
	switch phase {
	case joinRolloutFull, joinRolloutPrepare, joinRolloutActivate:
		return phase, nil
	default:
		return "", fmt.Errorf("invalid rollout phase %q", phase)
	}
}

// runFleetPreflightPlaybook gathers and caches every fleet host's facts, including
// the private addresses role convergence resolves peers from.
func runFleetPreflightPlaybook(ctx context.Context, ansibleDir string, common []string, report *deployJoinReport) error {
	preflightArgs := append(append([]string{}, common...), filepath.Join(ansibleDir, "preflight.yml"))
	phaseStarted := time.Now()
	err := ansiblePlaybookRunner(ctx, ansibleDir, preflightArgs)
	report.Timings = append(report.Timings, joinTiming{Phase: "preflight", DurationMS: time.Since(phaseStarted).Milliseconds()})
	if err != nil {
		return fmt.Errorf("fleet preflight: %w", err)
	}
	return nil
}

func deployJoinValidate(opts deployJoinOptions) (deployJoinReport, error) {
	rolloutPhase, err := normalizedJoinRolloutPhase(opts.RolloutPhase)
	if err != nil {
		return deployJoinReport{}, err
	}
	opts.RolloutPhase = rolloutPhase
	rolloutOverlapNodes := postgresRolloutOverlapNodes(opts.PostgresOverlapNodes)
	report := deployJoinReport{
		Node:           opts.Node,
		DatabaseNode:   canonicalComputeNodeName(opts.Node, roleComputeOnly),
		SSHHost:        opts.SSHHost,
		ManifestFile:   opts.ManifestFile,
		FleetPreflight: !opts.SkipFleetPreflight,
		Steps: []string{
			"validate manifest and locate the compute-only host",
			"generate an ephemeral Ansible inventory without changing git",
			"adopt the provider SSH target for this host only",
			"run complete-fleet preflight unless explicitly skipped",
			"converge control-plane peer access from the complete manifest",
			"stage trust material, signed release assets, and manifest",
			"verify the managed-host bootstrap contract and required runtime anchors",
			"converge the production compute-only Ansible role when that contract is absent or stale",
			"install the signed release while the database row remains drained",
			"render configuration, initialize host identity, and unseal supplied backup envelopes",
			"stage and verify the fleet unseal identity while the node remains drained",
			"wait for sockets, gateway, and systemd readiness",
			"verify every active compute daemon executes the installed release",
			"run the node-scoped doctor and verify the control-plane row before activation",
		},
	}
	if rolloutOverlapNodes < 1 {
		return report, errors.New("PostgreSQL rollout overlap must be positive")
	}
	if opts.ManifestFile == "" {
		return report, errors.New("--manifest-file is required")
	}
	if opts.Node == "" {
		return report, errors.New("--node is required")
	}
	if opts.SSHHost == "" {
		return report, errors.New("--ssh-host is required")
	}
	if opts.SSHUser == "" {
		// Keep direct callers and programmatic tests aligned with the
		// flag parser's production default.
		opts.SSHUser = "root"
	}
	if opts.SSHPort == 0 {
		opts.SSHPort = 22
	}
	if opts.SSHPort < 1 || opts.SSHPort > 65535 {
		return report, fmt.Errorf("--ssh-port %d is outside 1..65535", opts.SSHPort)
	}
	if opts.SSHHostKeySHA256 != "" {
		if err := nodeclaim.ValidateHostKeyFingerprint(opts.SSHHostKeySHA256); err != nil {
			return report, fmt.Errorf("--ssh-host-key-sha256: %w", err)
		}
	}
	if opts.StorageDevice != "" && !filepath.IsAbs(opts.StorageDevice) {
		return report, fmt.Errorf("--storage-device %q must be an absolute device path", opts.StorageDevice)
	}
	m, err := manifest.Load(opts.ManifestFile)
	if err != nil {
		return report, err
	}
	if errs := m.Validate(); errs != nil {
		return report, fmt.Errorf("invalid manifest: %w", errs)
	}
	var hostFound bool
	for _, host := range m.Fleet.Hosts {
		if host.Name != opts.Node {
			continue
		}
		hostFound = true
		if host.Role != roleComputeOnly {
			return report, fmt.Errorf("manifest host %q has role %q; join-node requires compute-only", opts.Node, host.Role)
		}
		if opts.StorageDevice == "" {
			opts.StorageDevice = host.StorageDevice
		}
	}
	if !hostFound {
		if !opts.FleetBundleVerified {
			return report, fmt.Errorf("manifest does not declare host %q; dynamic scale-out requires a verified signed FleetEnrollmentBundle", opts.Node)
		}
		dynamicHost, err := m.DynamicComputeHost(opts.Node, opts.StorageDevice)
		if err != nil {
			return report, fmt.Errorf("dynamic compute node %q is not authorized: %w", opts.Node, err)
		}
		if m.Fleet.ComputeNodeCount()+1 > m.Fleet.DynamicCompute.MaxNodes {
			return report, fmt.Errorf("dynamic compute policy allows at most %d compute nodes", m.Fleet.DynamicCompute.MaxNodes)
		}
		report.DynamicScale = true
		report.Steps[0] = "validate the signed dynamic-compute policy and one-time enrollment bundle"
		m.Fleet.Hosts = append(m.Fleet.Hosts, dynamicHost)
	}
	if opts.StorageDevice != "" && !filepath.IsAbs(opts.StorageDevice) {
		return report, fmt.Errorf("storage device %q must be an absolute device path", opts.StorageDevice)
	}
	if opts.FormatStorage && opts.StorageDevice == "" {
		return report, errors.New("--format-storage requires --storage-device or manifest fleet.hosts[].storage_device")
	}
	if m.Release.GitSHA == "" {
		return report, errors.New("manifest release.git_sha is empty")
	}
	report.ReleaseGitSHA = strings.TrimSpace(opts.ReleaseGitSHA)
	if report.ReleaseGitSHA == "" {
		report.ReleaseGitSHA = m.Release.GitSHA
	} else if !releaseinstall.ValidGitSHA(report.ReleaseGitSHA) {
		return report, fmt.Errorf("--release-git-sha %q is not a 40-character lowercase SHA", report.ReleaseGitSHA)
	}
	if opts.RepoRoot == "" {
		opts.RepoRoot = defaultRepoRoot()
	}
	if _, err := os.Stat(filepath.Join(opts.RepoRoot, "deploy/ansible/node_join.yml")); err != nil {
		return report, fmt.Errorf("repo root %q is missing deploy/ansible/node_join.yml: %w", opts.RepoRoot, err)
	}
	if opts.DryRun {
		return report, nil
	}
	retired, err := retiredComputeKeys(opts.AnsibleVarsFile,
		m.ArtifactSigner.Enabled && m.ArtifactSigner.RetireComputeKey)
	if err != nil {
		return report, err
	}
	required := map[string]string{
		"release-tarball":     opts.ReleaseTarball,
		"bootstrap-binary":    opts.BootstrapBinary,
		"cosign-binary":       opts.CosignBinary,
		"pki-dir":             opts.PKISource,
		"verify-key":          opts.VerifyKeySource,
		"compute-db-env":      opts.ComputeDBEnvSource,
		"storage-env":         opts.StorageEnvSource,
		"imaged-storage-env":  opts.ImagedStorageEnvSource,
		"runtime-bases-env":   opts.RuntimeBasesEnvSource,
		"fleet-age-recipient": opts.FleetAgeRecipientSource,
	}
	// node_join.yml removes a retired key from the node instead of staging
	// it, so the join needs that key only while it is not retired.
	if !retired.signKey || opts.SignKeySource != "" {
		required["sign-key"] = opts.SignKeySource
	}
	if !retired.fleetKey || opts.FleetAgeKeySource != "" {
		required["fleet-age-key"] = opts.FleetAgeKeySource
	}
	for name, path := range required {
		if path == "" {
			return report, fmt.Errorf("--%s is required for apply", name)
		}
		info, statErr := os.Stat(path)
		if statErr != nil {
			return report, fmt.Errorf("--%s: %w", name, statErr)
		}
		if name != "pki-dir" && !info.Mode().IsRegular() {
			return report, fmt.Errorf("--%s must be a regular file", name)
		}
	}
	grants, grantsErr := joinStorageGrants(opts)
	if grantsErr != nil {
		return report, grantsErr
	}
	if err := validateSharedStorageEnv(opts.StorageEnvSource, grants); err != nil {
		return report, fmt.Errorf("--storage-env: %w", err)
	}
	imagedGrants, grantsErr := grantableStorageEnv(opts.StorageEnvSource, grants)
	if grantsErr != nil {
		return report, fmt.Errorf("--storage-env: %w", grantsErr)
	}
	if err := validateImagedStorageEnv(opts.ImagedStorageEnvSource, imagedGrants); err != nil {
		return report, fmt.Errorf("--imaged-storage-env: %w", err)
	}
	for name, path := range map[string]string{
		"box-age-key":            opts.BoxAgeKeySource,
		"compute-db-roles":       opts.ComputeDBRolesSource,
		"rclone-envelope":        opts.RcloneEnvelope,
		"archive-creds-envelope": opts.ArchiveEnvelope,
	} {
		if path == "" {
			continue
		}
		info, statErr := os.Stat(path)
		if statErr != nil {
			return report, fmt.Errorf("--%s: %w", name, statErr)
		}
		if !info.Mode().IsRegular() {
			return report, fmt.Errorf("--%s must be a regular file", name)
		}
	}
	if (opts.RcloneEnvelope != "" || opts.ArchiveEnvelope != "") && opts.BoxAgeKeySource == "" {
		return report, errors.New("--rclone-envelope/--archive-creds-envelope require --box-age-key")
	}
	if (opts.RcloneEnvelope == "") != (opts.ArchiveEnvelope == "") {
		return report, errors.New("--rclone-envelope and --archive-creds-envelope must be supplied together")
	}
	if info, err := os.Stat(opts.BootstrapBinary); err == nil && info.Mode()&0o111 == 0 {
		return report, fmt.Errorf("--bootstrap-binary is not executable: %s", opts.BootstrapBinary)
	}
	if info, err := os.Stat(opts.CosignBinary); err == nil && info.Mode()&0o111 == 0 {
		return report, fmt.Errorf("--cosign-binary is not executable: %s", opts.CosignBinary)
	}
	// Node join stages this binary as the host's /usr/local/bin/cosign, which
	// verifies releases and platform base provenance.
	if _, err := os.Stat(opts.CosignBinary); err == nil {
		if err := releaseinstall.CheckCosignBinary(opts.CosignBinary, pinnedCosignSHA256); err != nil {
			return report, fmt.Errorf("--cosign-binary: %w", err)
		}
	}
	// A PKI source may be either a ready trust bundle or the operator-side
	// issuance root. Do not reject missing leaves here: the latter is allowed
	// to issue/refresh the compute-only leaves in copyTrustBundle below. The
	// trust-bundle and issuance-material validators are the authoritative
	// checks for those two supported input shapes.
	caCert, _ := pki.CARoot(opts.PKISource)
	if _, err := os.Stat(caCert); err != nil {
		return report, fmt.Errorf("--pki-dir missing %s: %w", caCert, err)
	}
	manifestSANs, err := joinHostSANs(m, opts.Node)
	if err != nil {
		return report, err
	}
	if err := pki.ValidateTrustBundleForNode(opts.PKISource, roleComputeOnly, manifestSANs, report.DatabaseNode); err != nil {
		if issuanceErr := pki.ValidateIssuanceMaterial(opts.PKISource, roleComputeOnly); issuanceErr != nil {
			return report, fmt.Errorf("--pki-dir is neither a valid compute trust bundle nor issuable operator PKI: trust validation failed; issuance=%w", issuanceErr)
		}
	}
	if !hasComputeDatabaseEnv(opts.ComputeDBEnvSource) {
		return report, errors.New("--compute-db-env must contain non-empty DATABASE_URL and FAAS_VMMD_DBURL entries")
	}
	if err := validateRuntimeBasesEnv(opts.RuntimeBasesEnvSource, m.Release.RuntimeBaseRefs); err != nil {
		return report, fmt.Errorf("--runtime-bases-env: %w", err)
	}
	if opts.FleetAgeKeySource != "" {
		if err := validateFleetAgePair(opts.FleetAgeKeySource, opts.FleetAgeRecipientSource); err != nil {
			return report, err
		}
	} else if _, err := secretbox.LoadRecipient(opts.FleetAgeRecipientSource); err != nil {
		return report, fmt.Errorf("--fleet-age-recipient: %w", err)
	}
	if opts.AnsibleVarsFile != "" {
		if _, err := os.Stat(opts.AnsibleVarsFile); err != nil {
			return report, fmt.Errorf("--ansible-vars-file: %w", err)
		}
	}
	if opts.SSHKnownHostsSource != "" {
		if _, err := os.Stat(opts.SSHKnownHostsSource); err != nil {
			return report, fmt.Errorf("--ssh-known-hosts-file: %w", err)
		}
	}
	if _, err := releaseAssetPath(opts.ReleaseTarball, releaseSigName); err != nil {
		return report, err
	}
	if _, err := releaseAssetPath(opts.ReleaseTarball, releaseSBOMName); err != nil {
		return report, err
	}
	return report, nil
}

func postgresRolloutOverlapNodes(configured int) int {
	if configured == 0 {
		return 1
	}
	return configured
}

func validateFleetAgePair(identityPath, recipientPath string) error {
	identity, err := secretbox.LoadHostKey(identityPath)
	if err != nil {
		return fmt.Errorf("--fleet-age-key: %w", err)
	}
	recipient, err := secretbox.LoadRecipient(recipientPath)
	if err != nil {
		return fmt.Errorf("--fleet-age-recipient: %w", err)
	}
	if identity.Recipient().String() != recipient.String() {
		return errors.New("--fleet-age-key and --fleet-age-recipient do not match")
	}
	return nil
}

func deployJoinApply(opts *deployJoinOptions, report *deployJoinReport) (int, error) {
	return deployJoinApplyWithContext(context.Background(), opts, report, nil)
}

func deployJoinApplyWithContext(ctx context.Context, opts *deployJoinOptions, report *deployJoinReport, progress func(nodejoin.Phase) error) (int, error) {
	joinStarted := time.Now()
	defer func() {
		report.Timings = append(report.Timings, joinTiming{Phase: "total", DurationMS: time.Since(joinStarted).Milliseconds()})
	}()
	if opts.RepoRoot == "" {
		opts.RepoRoot = defaultRepoRoot()
	}
	rolloutPhase, err := normalizedJoinRolloutPhase(opts.RolloutPhase)
	if err != nil {
		return 2, err
	}
	opts.RolloutPhase = rolloutPhase
	ansibleDir := filepath.Join(opts.RepoRoot, "deploy/ansible")
	bootstrapContractSHA256, err := joinBootstrapContractHash(ansibleDir, opts.AnsibleVarsFile)
	if err != nil {
		return 3, err
	}
	if err := requireComputeRoles(ansibleDir, opts.ConvergeRoles); err != nil {
		return 2, err
	}
	roleRecord, err := readComputeRoleRecord(opts.RoleRecordFile)
	if err != nil {
		return 2, err
	}
	tempRoot, err := os.MkdirTemp("", "gregale-node-join-")
	if err != nil {
		return 3, fmt.Errorf("create temporary inventory: %w", err)
	}
	defer func() { _ = os.RemoveAll(tempRoot) }()
	if opts.SSHHostKeySHA256 != "" {
		knownHostsPath := filepath.Join(tempRoot, "known_hosts")
		if opts.SSHKnownHostsSource != "" {
			body, readErr := os.ReadFile(opts.SSHKnownHostsSource)
			if readErr != nil {
				return 3, fmt.Errorf("read fleet known_hosts: %w", readErr)
			}
			if len(body) > 0 && body[len(body)-1] != '\n' {
				body = append(body, '\n')
			}
			if writeErr := os.WriteFile(knownHostsPath, body, 0o600); writeErr != nil {
				return 3, fmt.Errorf("seed fleet known_hosts: %w", writeErr)
			}
		}
		if err := verifySSHHostKey(ctx, *opts, knownHostsPath); err != nil {
			return 3, fmt.Errorf("verify SSH host key: %w", err)
		}
		opts.SSHKnownHostsFile = knownHostsPath
	}

	baseManifest, err := manifest.Load(opts.ManifestFile)
	if err != nil {
		return 1, err
	}
	expectedManifestHash, err := joinManifestHash(opts.ManifestFile)
	if err != nil {
		return 3, err
	}
	m, topologyManifestFile, err := effectiveJoinManifest(ctx, baseManifest, *opts, tempRoot)
	if err != nil {
		return 3, err
	}
	peerContractSHA256, err := joinPeerContractHash(ansibleDir, m, opts.AnsibleVarsFile, opts.StorageEnvSource, opts.ImagedStorageEnvSource, opts.FleetAgeKeySource, opts.FleetAgeRecipientSource)
	if err != nil {
		return 3, err
	}
	if opts.SSHKnownHostsSource != "" {
		if err := requireFleetKnownHosts(opts.SSHKnownHostsFile, m, opts.Node, opts.SSHHost, opts.SSHPort); err != nil {
			return 3, err
		}
	}
	// Preparation is deliberately non-disruptive and may run concurrently on
	// every node. Defer the shared release_bundles write to the serialized
	// activation lane so parallel prepare jobs cannot race the unique git SHA.
	if rolloutPhase != joinRolloutPrepare {
		if err := joinReleaseBundleRegistrar(ctx, opts.ReleaseTarball, report.ReleaseGitSHA, expectedManifestHash); err != nil {
			return 3, fmt.Errorf("register release bundle: %w", err)
		}
	}
	builderBaseRef := ""
	if digest := strings.TrimSpace(m.Release.BuilderBaseDigest); digest != "" {
		// The release manifest stores the immutable image digest; the
		// public repository name is the platform's documented builder-base
		// contract. Operators can override this through ansible-vars-file
		// with faas_builder_base_ref when using a mirror.
		builderBaseRef = "ghcr.io/poyrazk/builder-base@sha256:" + digest
	}
	// ADR-20261027090010 §2: the agent base the release was built with, when
	// the release manifest carries it; empty leaves group_vars'
	// imaged_agent_base_ref in force.
	agentBaseRef := joinAgentBaseRef(m.Release.AgentBaseDigest)
	manifestSANs, err := joinHostSANs(m, opts.Node)
	if err != nil {
		return 1, err
	}
	trustRoot := filepath.Join(tempRoot, "pki-trust")
	if err := copyTrustBundle(opts.PKISource, trustRoot, roleComputeOnly, manifestSANs, report.DatabaseNode); err != nil {
		return 3, fmt.Errorf("prepare compute trust bundle: %w", err)
	}
	candidateCAFingerprint, err := pki.LoadCertificateFingerprint(filepath.Join(trustRoot, "ca", "ca.crt"))
	if err != nil {
		return 3, fmt.Errorf("fingerprint candidate compute CA: %w", err)
	}
	files, err := renderManifestAnsibleFiles(m, tempRoot)
	if err != nil {
		return 1, fmt.Errorf("render temporary inventory: %w", err)
	}
	if opts.SkipFleetPreflight {
		privateAddresses, resolveErr := resolveJoinPrivateAddresses(ctx, m, joinPrivateAddressLookup)
		if resolveErr != nil {
			return 3, fmt.Errorf("resolve private addresses for skipped fleet preflight: %w", resolveErr)
		}
		seedJoinPrivateAddressFacts(files, privateAddresses)
	}
	// The manifest-rendered inventory and the operator vars are convergence
	// inputs too: hash them before the per-run connection overrides below
	// (temporary known_hosts and key paths) so they move the contract only
	// when the configuration they render moves.
	environmentSHA256, err := controlPlaneEnvironmentHash(tempRoot, files, opts.AnsibleVarsFile)
	if err != nil {
		return 3, err
	}
	bootstrapContractSHA256 = joinContractWithEnvironment(bootstrapContractSHA256, environmentSHA256)
	if roleRecord, err = withJoinRecordEnvironment(roleRecord, environmentSHA256); err != nil {
		return 3, err
	}
	for i := range files {
		base := filepath.Base(files[i].Path)
		if base == opts.Node+".yml" {
			files[i].Body = overrideJoinHostVars(files[i].Body, opts)
		}
		if err := writeGeneratedAnsibleFile(files[i].Path, files[i].Body, true); err != nil {
			return 3, fmt.Errorf("write temporary inventory: %w", err)
		}
	}

	nodeKeyDir := filepath.Join(tempRoot, "node-key")
	if err := os.MkdirAll(nodeKeyDir, 0o700); err != nil {
		return 3, fmt.Errorf("create temporary node key directory: %w", err)
	}
	priv, pub, err := generateNodeKeyPEM()
	if err != nil {
		return 3, err
	}
	nodeKeySource := filepath.Join(nodeKeyDir, "node.key")
	nodePubSource := filepath.Join(nodeKeyDir, "node.pub")
	if err := os.WriteFile(nodeKeySource, priv, 0o400); err != nil {
		return 3, fmt.Errorf("write temporary node key: %w", err)
	}
	if err := os.WriteFile(nodePubSource, pub, 0o444); err != nil {
		return 3, fmt.Errorf("write temporary node public key: %w", err)
	}

	signature, err := releaseAssetPath(opts.ReleaseTarball, releaseSigName)
	if err != nil {
		return 3, err
	}
	sbom, err := releaseAssetPath(opts.ReleaseTarball, releaseSBOMName)
	if err != nil {
		return 3, err
	}
	vars := map[string]any{
		"faas_join_inventory_name":             opts.Node,
		"faas_join_database_node":              report.DatabaseNode,
		"faas_join_release_git_sha":            report.ReleaseGitSHA,
		"faas_join_manifest_source":            topologyManifestFile,
		"faas_join_bootstrap_binary_source":    opts.BootstrapBinary,
		"faas_join_cosign_binary_source":       opts.CosignBinary,
		"faas_join_pki_source":                 trustRoot,
		"faas_join_sign_key_source":            opts.SignKeySource,
		"faas_join_verify_key_source":          opts.VerifyKeySource,
		"faas_join_compute_db_env_source":      opts.ComputeDBEnvSource,
		"faas_join_compute_db_roles_source":    opts.ComputeDBRolesSource,
		"faas_join_storage_env_source":         opts.StorageEnvSource,
		"faas_join_imaged_storage_env_source":  opts.ImagedStorageEnvSource,
		"faas_join_runtime_bases_env_source":   opts.RuntimeBasesEnvSource,
		"faas_join_storage_device":             opts.StorageDevice,
		"faas_join_format_storage":             opts.FormatStorage,
		"faas_join_box_age_key_source":         opts.BoxAgeKeySource,
		"faas_join_fleet_age_key_source":       opts.FleetAgeKeySource,
		"faas_join_fleet_age_recipient_source": opts.FleetAgeRecipientSource,
		"faas_join_rclone_envelope_source":     opts.RcloneEnvelope,
		"faas_join_archive_envelope_source":    opts.ArchiveEnvelope,
		"faas_join_node_key_source":            nodeKeySource,
		"faas_join_node_pub_source":            nodePubSource,
		"faas_join_release_tarball_source":     opts.ReleaseTarball,
		"faas_join_release_signature_source":   signature,
		"faas_join_release_sbom_source":        sbom,
		"faas_join_builder_base_ref":           builderBaseRef,
		"faas_join_agent_base_ref":             agentBaseRef,
		"faas_join_sandbox_desktop_base_ref":   releaseImageRef("sandbox-desktop", m.Release.SandboxDesktopDigest),
		"faas_join_bootstrap_contract_sha256":  bootstrapContractSHA256,
		"faas_join_peer_contract_sha256":       peerContractSHA256,
		"faas_join_environment_sha256":         environmentSHA256,
		"faas_join_rollout_phase":              rolloutPhase,
		"faas_join_converge_roles_requested":   joinRolesVar(opts.ConvergeRoles),
		"faas_join_role_record":                roleRecord,
		"faas_join_candidate_ca_fingerprint":   candidateCAFingerprint,
		"faas_postgres_rollout_overlap_nodes":  postgresRolloutOverlapNodes(opts.PostgresOverlapNodes),
		// A clean provider-created host does not have the release binary or
		// rendered daemon configuration yet. Defer bootstrap service handlers
		// and readiness verification until node_join.yml has installed and
		// rendered both; its final play restarts and verifies every daemon.
		"faas_join_defer_service_handlers": true,
	}
	if opts.StorageGrants {
		// Set only when asked, so a faas_storage_grants value from
		// --ansible-vars-file or the inventory stands when the flag is absent.
		vars["faas_storage_grants"] = true
	}
	varsPath := filepath.Join(tempRoot, "join-vars.json")
	body, err := json.Marshal(vars)
	if err != nil {
		return 3, fmt.Errorf("encode Ansible variables: %w", err)
	}
	if err := os.WriteFile(varsPath, body, 0o600); err != nil {
		return 3, fmt.Errorf("write Ansible variables: %w", err)
	}
	localPrepareDuration := time.Since(joinStarted)
	report.Timings = append(report.Timings, joinTiming{Phase: "prepare_local", DurationMS: localPrepareDuration.Milliseconds()})

	common := []string{"-i", filepath.Join(tempRoot, "inventory", "hosts.ini")}
	if opts.SSHKnownHostsSource != "" {
		common = append(common, "--ssh-common-args", "-o UserKnownHostsFile="+opts.SSHKnownHostsFile+" -o StrictHostKeyChecking=yes")
	}
	if opts.AnsibleVarsFile != "" {
		common = append(common, "-e", "@"+opts.AnsibleVarsFile)
	}
	common = append(common, "-e", "@"+varsPath)
	if rolloutPhase != joinRolloutActivate && !opts.SkipFleetPreflight {
		if progress != nil {
			if err := progress(nodejoin.PhasePreflight); err != nil {
				return 3, fmt.Errorf("record preflight phase: %w", err)
			}
		}
		if err := runFleetPreflightPlaybook(ctx, ansibleDir, common, report); err != nil {
			return 3, err
		}
	}
	if progress != nil {
		if err := progress(nodejoin.PhaseConverging); err != nil {
			return 3, fmt.Errorf("record converging phase: %w", err)
		}
	}
	// Preparation runs concurrently across nodes, so it must not mutate the
	// shared control plane. Activation is serialized by cd-platform and keeps
	// this topology convergence immediately ahead of the node drain.
	if rolloutPhase != joinRolloutPrepare {
		controlPlaneArgs := append(append([]string{}, common...), "--limit", "control_plane", filepath.Join(ansibleDir, "node_join_control_plane.yml"))
		phaseStarted := time.Now()
		controlPlaneErr := ansiblePlaybookRunner(ctx, ansibleDir, controlPlaneArgs)
		report.Timings = append(report.Timings, joinTiming{Phase: "control_plane_convergence", DurationMS: time.Since(phaseStarted).Milliseconds()})
		if controlPlaneErr != nil {
			return 3, fmt.Errorf("control-plane topology convergence: %w", controlPlaneErr)
		}
	}
	joinArgs := append(append([]string{}, common...), "--limit", opts.Node)
	if rolloutPhase == joinRolloutActivate {
		// A prepare run never converges roles (ADR-20261025095348). With a current
		// contract there is nothing to converge, so activation starts at the
		// prepared marker; with a stale one it runs the playbook from the top,
		// converging roles before the drain and skipping the finished pre-stage.
		current, err := joinBootstrapContractProbe(ctx, ansibleDir, common, opts.Node, bootstrapContractSHA256, tempRoot)
		if err != nil {
			return 3, err
		}
		if current {
			joinArgs = append(joinArgs, "--start-at-task", "Verify the prepared rollout marker")
		} else {
			// Role convergence reads every peer's private address from the
			// fleet preflight's cached facts, which this activation job never
			// gathered: the rc.314 overlay role refused fsn-1 and fsn-3.
			if !opts.SkipFleetPreflight {
				if err := runFleetPreflightPlaybook(ctx, ansibleDir, common, report); err != nil {
					return 3, err
				}
			}
			report.RolesConverged = true
		}
	}
	joinArgs = append(joinArgs, filepath.Join(ansibleDir, "node_join.yml"))
	phaseStarted := time.Now()
	joinErr := ansiblePlaybookRunner(ctx, ansibleDir, joinArgs)
	nodePhaseName := "node_convergence"
	switch rolloutPhase {
	case joinRolloutPrepare:
		nodePhaseName = "node_preparation"
	case joinRolloutActivate:
		nodePhaseName = "node_activation"
	}
	report.Timings = append(report.Timings, joinTiming{Phase: nodePhaseName, DurationMS: time.Since(phaseStarted).Milliseconds()})
	if joinErr != nil {
		return 3, fmt.Errorf("node adoption: %w", joinErr)
	}
	if rolloutPhase == joinRolloutPrepare {
		report.Prepared = true
		return 0, nil
	}
	if progress != nil {
		if err := progress(nodejoin.PhaseVerifying); err != nil {
			return 3, fmt.Errorf("record verifying phase: %w", err)
		}
	}
	phaseStarted = time.Now()
	verifyErr := joinControlPlaneVerifier(ctx, report, expectedManifestHash)
	report.Timings = append(report.Timings, joinTiming{Phase: "verify_activate", DurationMS: time.Since(phaseStarted).Milliseconds()})
	if verifyErr != nil {
		return 3, fmt.Errorf("control-plane readiness gate: %w", verifyErr)
	}
	// The accepted SBOM baseline advances only after the controller has
	// verified and activated the database row. If the remote write fails,
	// immediately return the row to drained so an unaccepted release cannot
	// remain eligible for customer admission.
	acceptArgs := append(append([]string{}, common...), "--limit", opts.Node, filepath.Join(ansibleDir, "node_join_accept_release.yml"))
	phaseStarted = time.Now()
	acceptErr := ansiblePlaybookRunner(ctx, ansibleDir, acceptArgs)
	report.Timings = append(report.Timings, joinTiming{Phase: "accept_release_baseline", DurationMS: time.Since(phaseStarted).Milliseconds()})
	if acceptErr != nil {
		deactivateErr := joinControlPlaneDeactivator(context.WithoutCancel(ctx), report)
		return 3, errors.Join(fmt.Errorf("accept activated release baseline: %w", acceptErr), deactivateErr)
	}
	report.Applied = true
	return 0, nil
}

// effectiveJoinManifest overlays durable dynamic membership onto the signed
// release manifest for topology rendering. The signed file remains the
// release/configuration identity (and therefore the manifest_hash stored in
// release_bundles); only fleet.hosts is expanded for Ansible, SAN issuance,
// and the joining node's runtime view.
func effectiveJoinManifest(ctx context.Context, base *manifest.Manifest, opts deployJoinOptions, tempRoot string) (*manifest.Manifest, string, error) {
	policy := base.Fleet.DynamicCompute
	if policy == nil || !policy.Enabled {
		return base, opts.ManifestFile, nil
	}
	declared := make(map[string]manifest.Host, len(base.Fleet.Hosts))
	for _, host := range base.Fleet.Hosts {
		declared[host.Name] = host
	}
	_, targetDeclared := declared[opts.Node]
	if !targetDeclared && !opts.FleetBundleVerified {
		return nil, "", fmt.Errorf("dynamic compute node %q requires a verified signed FleetEnrollmentBundle", opts.Node)
	}

	store, closeStore, err := computeNodesStoreOpener()
	if err != nil {
		return nil, "", fmt.Errorf("load dynamic compute topology: %w", err)
	}
	defer closeStore()
	rows, err := store.ListComputeNodes(ctx, true)
	if err != nil {
		return nil, "", fmt.Errorf("list dynamic compute topology: %w", err)
	}

	dynamicHosts := make(map[string]manifest.Host)
	for _, row := range rows {
		name, ok := dynamicManifestNodeName(row.Name)
		if !ok {
			continue
		}
		if _, isStatic := declared[name]; isStatic {
			continue
		}
		// The registry can also contain legacy service-discovery aliases such
		// as vmmd.faas. They are compute-only rows, but they are not fleet
		// members admitted by this dynamic policy. Only reconstruct names in
		// the policy namespace; a matching name still passes the full policy
		// and target checks below.
		if !strings.HasPrefix(name, policy.NamePrefix) {
			continue
		}
		if row.Lifecycle == state.NodeLifecycleRetired {
			if name == opts.Node {
				return nil, "", fmt.Errorf("dynamic compute node %q is retired and cannot be re-enrolled", name)
			}
			continue
		}
		if row.Role == nil || *row.Role != roleComputeOnly {
			continue
		}
		host, hostErr := base.DynamicComputeHost(name, "")
		if hostErr != nil {
			return nil, "", fmt.Errorf("registered dynamic compute node %q violates the signed policy: %w", name, hostErr)
		}
		expectedTarget, targetErr := manifest.TCPURL(host.Address)
		if targetErr != nil {
			return nil, "", fmt.Errorf("derive target for registered dynamic compute node %q: %w", name, targetErr)
		}
		if row.TargetURL != expectedTarget {
			return nil, "", fmt.Errorf("registered dynamic compute node %q target_url is %q, want policy-derived %q", name, row.TargetURL, expectedTarget)
		}
		dynamicHosts[name] = host
	}

	if !targetDeclared {
		host, hostErr := base.DynamicComputeHost(opts.Node, opts.StorageDevice)
		if hostErr != nil {
			return nil, "", fmt.Errorf("authorize dynamic compute node %q: %w", opts.Node, hostErr)
		}
		// A retry may already have registered the row. Preserve the signed
		// claim's storage contract while requiring the DB endpoint to match.
		dynamicHosts[opts.Node] = host
	}
	if len(dynamicHosts) == 0 {
		return base, opts.ManifestFile, nil
	}
	if base.Fleet.ComputeNodeCount()+len(dynamicHosts) > policy.MaxNodes {
		return nil, "", fmt.Errorf("dynamic compute topology would contain %d nodes; signed policy allows %d",
			base.Fleet.ComputeNodeCount()+len(dynamicHosts), policy.MaxNodes)
	}

	effective := *base
	effective.Fleet = base.Fleet
	effective.Fleet.Hosts = append([]manifest.Host(nil), base.Fleet.Hosts...)
	names := make([]string, 0, len(dynamicHosts))
	for name := range dynamicHosts {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		effective.Fleet.Hosts = append(effective.Fleet.Hosts, dynamicHosts[name])
	}
	if errs := effective.Validate(); errs != nil {
		return nil, "", fmt.Errorf("effective dynamic compute topology is invalid: %w", errs)
	}
	body, err := yaml.Marshal(&effective)
	if err != nil {
		return nil, "", fmt.Errorf("encode effective dynamic compute topology: %w", err)
	}
	path := filepath.Join(tempRoot, "effective-manifest.yaml")
	if err := os.WriteFile(path, body, 0o600); err != nil {
		return nil, "", fmt.Errorf("write effective dynamic compute topology: %w", err)
	}
	return &effective, path, nil
}

func dynamicManifestNodeName(databaseName string) (string, bool) {
	const suffix = ".faas"
	if !strings.HasSuffix(databaseName, suffix) {
		return "", false
	}
	name := strings.TrimSuffix(databaseName, suffix)
	if name == "" {
		return "", false
	}
	return name, true
}

func joinPeerContractHash(ansibleDir string, m *manifest.Manifest, inputFiles ...string) (string, error) {
	roots := []string{
		"node_join_control_plane.yml",
		"roles/_shared",
		"roles/postgres_capacity",
		"roles/nftables",
		"roles/control_plane_peer_access",
	}
	var paths []string
	for _, root := range roots {
		path := filepath.Join(ansibleDir, root)
		if err := filepath.WalkDir(path, func(path string, entry os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !entry.IsDir() {
				paths = append(paths, path)
			}
			return nil
		}); err != nil {
			return "", fmt.Errorf("walk control-plane peer contract %s: %w", root, err)
		}
	}
	sort.Strings(paths)
	hash := sha256.New()
	fleetBody, err := json.Marshal(m.Fleet)
	if err != nil {
		return "", fmt.Errorf("encode fleet peer contract: %w", err)
	}
	_, _ = hash.Write([]byte("fleet\x00"))
	_, _ = hash.Write(fleetBody)
	_, _ = hash.Write([]byte{0})
	for _, path := range append(paths, inputFiles...) {
		if strings.TrimSpace(path) == "" {
			continue
		}
		body, readErr := os.ReadFile(path)
		if readErr != nil {
			return "", fmt.Errorf("read control-plane peer contract input %s: %w", path, readErr)
		}
		rel, relErr := filepath.Rel(ansibleDir, path)
		if relErr != nil || strings.HasPrefix(rel, "..") {
			rel = filepath.Base(path)
		}
		_, _ = io.WriteString(hash, filepath.ToSlash(rel))
		_, _ = hash.Write([]byte{0})
		_, _ = hash.Write(body)
		_, _ = hash.Write([]byte{0})
	}
	return "sha256:" + hex.EncodeToString(hash.Sum(nil)), nil
}

// joinBootstrapContractHash fingerprints every input of the compute
// bootstrap play. The operator vars file (cd-compute's
// COMPUTE_ANSIBLE_VARS_B64) is an input: a variable-only change used to leave
// the fingerprint unchanged, so the release-only fast path skipped role
// convergence and the new value never reached a node. An empty varsFile
// (no operator vars) contributes nothing, keeping that hash unchanged.
func joinBootstrapContractHash(ansibleDir, varsFile string) (string, error) {
	bootstrapBody, err := os.ReadFile(filepath.Join(ansibleDir, "bootstrap.yml"))
	if err != nil {
		return "", fmt.Errorf("read compute bootstrap playbook: %w", err)
	}
	computePlaybook, roleNames, err := computeBootstrapContract(bootstrapBody)
	if err != nil {
		return "", fmt.Errorf("select compute bootstrap contract: %w", err)
	}
	roots := append([]string{"node_join.yml", "requirements.yml"}, bootstrapSharedContractRoots("compute_nodes")...)
	for _, roleName := range roleNames {
		roots = append(roots, filepath.Join("roles", roleName))
	}
	paths, err := ansibleContractFiles(ansibleDir, roots)
	if err != nil {
		return "", err
	}
	hash := sha256.New()
	if _, err := io.WriteString(hash, "bootstrap.compute.yml\x00"); err != nil {
		return "", fmt.Errorf("hash compute bootstrap path: %w", err)
	}
	if _, err := hash.Write(computePlaybook); err != nil {
		return "", fmt.Errorf("hash compute bootstrap body: %w", err)
	}
	if _, err := hash.Write([]byte{0}); err != nil {
		return "", fmt.Errorf("hash compute bootstrap separator: %w", err)
	}
	for _, path := range paths {
		rel, err := filepath.Rel(ansibleDir, path)
		if err != nil {
			return "", fmt.Errorf("relativize bootstrap contract path %s: %w", path, err)
		}
		if _, err := io.WriteString(hash, filepath.ToSlash(rel)); err != nil {
			return "", fmt.Errorf("hash bootstrap contract path %s: %w", rel, err)
		}
		if _, err := hash.Write([]byte{0}); err != nil {
			return "", fmt.Errorf("hash bootstrap contract separator: %w", err)
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return "", fmt.Errorf("read bootstrap contract path %s: %w", rel, err)
		}
		if _, err := hash.Write(body); err != nil {
			return "", fmt.Errorf("hash bootstrap contract path %s: %w", rel, err)
		}
		if _, err := hash.Write([]byte{0}); err != nil {
			return "", fmt.Errorf("hash bootstrap contract separator: %w", err)
		}
	}
	if strings.TrimSpace(varsFile) != "" {
		vars, err := os.ReadFile(varsFile)
		if err != nil {
			return "", fmt.Errorf("read compute Ansible variables: %w", err)
		}
		_, _ = io.WriteString(hash, "operator-vars\x00")
		_, _ = hash.Write(vars)
		_, _ = hash.Write([]byte{0})
	}
	return "sha256:" + hex.EncodeToString(hash.Sum(nil)), nil
}

// computeBootstrapContract extracts only plays that target compute_nodes and
// the role names those plays reference. Control-plane-only role changes must
// not invalidate every managed compute host and turn a release rollout into a
// full OS bootstrap. The selected play bodies are part of the hash, so adding,
// removing, reordering, or changing a compute pre-task still invalidates the
// contract without maintaining a second handwritten role list.
// bootstrapSharedContractRoots lists the non-role inputs a bootstrap play for
// group reads: the task library roles include by path (roles/_shared, and
// tasks/ via role_path), the play-level vars directory, and the group's
// committed group_vars. Missing directories are skipped by the walkers.
func bootstrapSharedContractRoots(group string) []string {
	return []string{"roles/_shared", "tasks", "vars", filepath.Join("group_vars", group)}
}

// ansibleContractFiles returns every file under roots (relative to
// ansibleDir), sorted. A root that does not exist contributes nothing, so a
// removed optional directory changes the hash instead of failing the join.
func ansibleContractFiles(ansibleDir string, roots []string) ([]string, error) {
	var paths []string
	for _, root := range roots {
		path := filepath.Join(ansibleDir, root)
		if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err := filepath.WalkDir(path, func(path string, entry os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() {
				return nil
			}
			paths = append(paths, path)
			return nil
		}); err != nil {
			return nil, fmt.Errorf("walk bootstrap contract %s: %w", root, err)
		}
	}
	sort.Strings(paths)
	return paths, nil
}

func computeBootstrapContract(body []byte) ([]byte, []string, error) {
	return bootstrapPlayContract(body, "compute_nodes")
}

// bootstrapPlayContract selects the bootstrap.yml plays whose hosts pattern
// names group, and the roles those plays apply.
func bootstrapPlayContract(body []byte, group string) ([]byte, []string, error) {
	var document yaml.Node
	if err := yaml.Unmarshal(body, &document); err != nil {
		return nil, nil, err
	}
	if len(document.Content) != 1 || document.Content[0].Kind != yaml.SequenceNode {
		return nil, nil, errors.New("bootstrap.yml must contain a sequence of plays")
	}
	selected := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
	roles := make(map[string]struct{})
	for _, play := range document.Content[0].Content {
		if play.Kind != yaml.MappingNode {
			continue
		}
		hosts := mappingValue(play, "hosts")
		if hosts == nil || !strings.Contains(hosts.Value, group) {
			continue
		}
		selected.Content = append(selected.Content, play)
		roleList := mappingValue(play, "roles")
		if roleList == nil || roleList.Kind != yaml.SequenceNode {
			continue
		}
		for _, item := range roleList.Content {
			var name string
			switch item.Kind {
			case yaml.ScalarNode:
				name = item.Value
			case yaml.MappingNode:
				if role := mappingValue(item, "role"); role != nil {
					name = role.Value
				}
			}
			name = strings.TrimSpace(name)
			if name != "" {
				roles[name] = struct{}{}
			}
		}
	}
	if len(selected.Content) == 0 {
		return nil, nil, fmt.Errorf("bootstrap.yml has no %s play", group)
	}
	roleNames := make([]string, 0, len(roles))
	for name := range roles {
		roleNames = append(roleNames, name)
	}
	sort.Strings(roleNames)
	selectedBody, err := yaml.Marshal(selected)
	if err != nil {
		return nil, nil, err
	}
	return selectedBody, roleNames, nil
}

func mappingValue(node *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == key {
			return node.Content[i+1]
		}
	}
	return nil
}

func registerJoinReleaseBundle(ctx context.Context, tarballPath, expectedGitSHA, expectedManifestHash string) error {
	packed, err := os.ReadFile(tarballPath)
	if err != nil {
		return fmt.Errorf("read tarball: %w", err)
	}
	manifestBytes, err := extractTarballMember(packed, releaseinstall.ManifestName)
	if err != nil {
		return fmt.Errorf("read embedded release manifest: %w", err)
	}
	var releaseManifest releaseinstall.Manifest
	if err := json.Unmarshal(manifestBytes, &releaseManifest); err != nil {
		return fmt.Errorf("decode embedded release manifest: %w", err)
	}
	if err := releaseinstall.ValidateManifest(releaseManifest); err != nil {
		return fmt.Errorf("validate embedded release manifest: %w", err)
	}
	if releaseManifest.GitSHA != expectedGitSHA {
		return fmt.Errorf("embedded release git_sha=%s does not match requested %s", releaseManifest.GitSHA, expectedGitSHA)
	}
	if releaseManifest.ManifestHash != expectedManifestHash {
		return fmt.Errorf("embedded release manifest_hash=%s does not match topology manifest %s", releaseManifest.ManifestHash, expectedManifestHash)
	}

	pool, err := openPgPoolFromEnv(ctx)
	if err != nil {
		return err
	}
	defer pool.Close()
	store := releaseinstall.NewStore(pool)
	existing, err := store.GetByGitSHA(ctx, expectedGitSHA)
	if err == nil {
		if existing.ManifestHash != releaseManifest.ManifestHash || !sameReleaseDaemonHashes(existing.DaemonHashes, releaseManifest.DaemonHashes) {
			return fmt.Errorf("existing release_bundles row for %s does not match the signed release manifest", expectedGitSHA)
		}
		return nil
	}
	if !errors.Is(err, releaseinstall.ErrNotFound) {
		return fmt.Errorf("look up release_bundles: %w", err)
	}
	if _, err := store.Insert(ctx, releaseinstall.FromManifest(releaseManifest)); err != nil {
		return fmt.Errorf("insert release_bundles: %w", err)
	}
	return nil
}

func sameReleaseDaemonHashes(left, right map[string]string) bool {
	if len(left) != len(right) {
		return false
	}
	for name, hash := range right {
		if left[name] != hash {
			return false
		}
	}
	return true
}

func refreshNodeJoinLease(ctx context.Context, store nodejoin.Store, nodeName, owner string, ttl time.Duration, done <-chan struct{}) {
	interval := nodeJoinLeaseRefreshInterval(ttl)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			return
		case <-ctx.Done():
			return
		case <-ticker.C:
			_ = store.RefreshLease(ctx, nodeName, owner, ttl)
		}
	}
}

func nodeJoinLeaseRefreshInterval(ttl time.Duration) time.Duration {
	interval := ttl / 3
	if interval < time.Second {
		return time.Second
	}
	return interval
}

func verifyAndActivateJoinedNode(ctx context.Context, report *deployJoinReport, expectedManifestHash string) error {
	store, closeFn, err := computeNodesStoreOpener()
	if err != nil {
		return err
	}
	defer closeFn()
	row, err := store.ComputeNodeByName(ctx, report.DatabaseNode)
	if err != nil {
		return fmt.Errorf("lookup %s: %w", report.DatabaseNode, err)
	}
	if row.Role == nil || *row.Role != roleComputeOnly {
		return fmt.Errorf("row role is %q, want %q", pointerString(row.Role), roleComputeOnly)
	}
	if row.ReleaseID == nil || *row.ReleaseID != report.ReleaseGitSHA {
		return fmt.Errorf("row release_id is %q, want %q", pointerString(row.ReleaseID), report.ReleaseGitSHA)
	}
	if row.ManifestHash == nil || *row.ManifestHash != expectedManifestHash {
		return fmt.Errorf("row manifest_hash is %q, want %q", pointerString(row.ManifestHash), expectedManifestHash)
	}
	if row.HostCertificate == nil || strings.TrimSpace(*row.HostCertificate) == "" {
		return fmt.Errorf("row host_certificate is empty; the node identity was not stamped")
	}
	if row.CertFingerprint == nil || strings.TrimSpace(*row.CertFingerprint) == "" {
		return fmt.Errorf("row cert_fingerprint is empty; the node identity was not stamped")
	}
	if err := validateComputeTargetURL(row.TargetURL); err != nil {
		return err
	}
	// Establish a fresh liveness baseline before making a long-idle standby
	// admitting. Peer schedds compare last_heartbeat_at with the 90-second
	// staleness budget and can observe the activation immediately. Leaving the
	// old timestamp in place lets that observer demote an otherwise healthy
	// node before its owner runs its first heartbeat tick. Nodes older than the
	// recovery inventory window then cannot recover without operator action.
	if err := store.HeartbeatComputeNode(ctx, row.ID); err != nil {
		return fmt.Errorf("refresh row %s heartbeat before activation: %w", row.ID, err)
	}
	if !row.Active {
		if err := store.SetComputeNodeActive(ctx, row.ID, true); err != nil {
			return fmt.Errorf("activate row %s: %w", row.ID, err)
		}
	}
	return nil
}

func deactivateJoinedNode(ctx context.Context, report *deployJoinReport) error {
	store, closeFn, err := computeNodesStoreOpener()
	if err != nil {
		return fmt.Errorf("re-drain %s after baseline failure: %w", report.DatabaseNode, err)
	}
	defer closeFn()
	row, err := store.ComputeNodeByName(ctx, report.DatabaseNode)
	if err != nil {
		return fmt.Errorf("re-drain lookup %s: %w", report.DatabaseNode, err)
	}
	if err := store.SetComputeNodeActive(ctx, row.ID, false); err != nil {
		return fmt.Errorf("re-drain row %s: %w", row.ID, err)
	}
	return nil
}

func validateComputeTargetURL(raw string) error {
	if !strings.HasPrefix(raw, "tcp://") {
		return fmt.Errorf("compute target_url %q is not a tcp endpoint", raw)
	}
	hostPort := strings.TrimPrefix(raw, "tcp://")
	host, _, err := net.SplitHostPort(hostPort)
	if err != nil || host == "" {
		return fmt.Errorf("compute target_url %q is not a valid host:port", raw)
	}
	if host == "0.0.0.0" || host == "::" || host == "127.0.0.1" || host == "localhost" {
		return fmt.Errorf("compute target_url %q is not a stable routable endpoint", raw)
	}
	return nil
}

// verifySSHHostKey resolves the provider connection address once and pins the
// observed key to the fingerprint authorized by the signed enrollment
// bundle. The resulting known_hosts file is passed to Ansible with strict
// checking enabled; no operator workstation state is implicitly trusted.
func verifySSHHostKey(ctx context.Context, opts deployJoinOptions, knownHostsPath string) error {
	if opts.SSHHostKeySHA256 == "" {
		return nil
	}
	keyscan := exec.CommandContext(ctx, "ssh-keyscan", "-T", "10", "-p", strconv.Itoa(opts.SSHPort), opts.SSHHost)
	keys, err := keyscan.Output()
	if err != nil {
		return fmt.Errorf("ssh-keyscan %s:%d: %w", opts.SSHHost, opts.SSHPort, err)
	}
	if len(keys) == 0 {
		return fmt.Errorf("ssh-keyscan %s:%d returned no host keys", opts.SSHHost, opts.SSHPort)
	}
	observedPath := knownHostsPath + ".observed"
	if err := os.WriteFile(observedPath, keys, 0o600); err != nil {
		return fmt.Errorf("write observed SSH host keys: %w", err)
	}
	defer func() { _ = os.Remove(observedPath) }()
	fingerprint := exec.CommandContext(ctx, "ssh-keygen", "-lf", observedPath, "-E", "sha256")
	fingerprints, err := fingerprint.Output()
	if err != nil {
		return fmt.Errorf("ssh-keygen fingerprint: %w", err)
	}
	if !fingerprintMatches(string(fingerprints), opts.SSHHostKeySHA256) {
		return fmt.Errorf("observed host key fingerprint does not match signed %s", opts.SSHHostKeySHA256)
	}
	knownHosts, err := os.OpenFile(knownHostsPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open temporary known_hosts: %w", err)
	}
	if _, err := knownHosts.Write(keys); err != nil {
		_ = knownHosts.Close()
		return fmt.Errorf("append temporary known_hosts: %w", err)
	}
	if err := knownHosts.Close(); err != nil {
		return fmt.Errorf("close temporary known_hosts: %w", err)
	}
	return nil
}

// requireFleetKnownHosts prevents a per-node rollout from silently falling
// back to a long-lived runner's ambient SSH trust while the fleet preflight
// contacts peers. Every stable manifest address must appear in the
// operator-verified file. The selected provider address is appended only
// after its observed key matches the separately authorized fingerprint.
func requireFleetKnownHosts(path string, m *manifest.Manifest, targetNode, targetSSHHost string, targetSSHPort int) error {
	for _, host := range m.Fleet.Hosts {
		address := ""
		port := 22
		if host.Name == targetNode && strings.TrimSpace(targetSSHHost) != "" {
			address = strings.TrimSpace(targetSSHHost)
			if targetSSHPort != 0 {
				port = targetSSHPort
			}
		} else {
			runtimeAddress := strings.TrimSpace(host.Address)
			if parsed, _, err := manifest.ParseHostPort(runtimeAddress); err == nil {
				address = parsed
			} else if runtimeAddress != "" && !strings.Contains(runtimeAddress, ":") {
				address = runtimeAddress
			} else {
				address = strings.TrimSpace(host.Name)
			}
		}
		lookupName := address
		if port != 22 {
			lookupName = net.JoinHostPort(address, strconv.Itoa(port))
		}
		lookup := exec.Command("ssh-keygen", "-F", lookupName, "-f", path)
		if err := lookup.Run(); err != nil {
			return fmt.Errorf("fleet known_hosts has no verified key for manifest host %s (%s)", host.Name, lookupName)
		}
	}
	return nil
}

func fingerprintMatches(output, expected string) bool {
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) > 1 && fields[1] == expected {
			return true
		}
	}
	return false
}

func pointerString(v *string) string {
	if v == nil {
		return "<nil>"
	}
	return *v
}

func resolveJoinArtifacts(opts *deployJoinOptions) {
	if opts.ArtifactDir == "" {
		return
	}
	resolve := func(current *string, name string) {
		if *current == "" {
			*current = filepath.Join(opts.ArtifactDir, name)
		}
	}
	resolveIfPresent := func(current *string, name string) {
		if *current != "" {
			return
		}
		candidate := filepath.Join(opts.ArtifactDir, name)
		if _, err := os.Stat(candidate); err == nil {
			*current = candidate
		}
	}
	resolve(&opts.ReleaseTarball, releaseTarballName)
	resolve(&opts.BootstrapBinary, "gregalectl-linux-amd64")
	resolve(&opts.CosignBinary, "cosign-linux-amd64")
	resolve(&opts.PKISource, "pki")
	resolve(&opts.SignKeySource, "sign.key")
	resolve(&opts.VerifyKeySource, "sign-pub.pem")
	resolve(&opts.ComputeDBEnvSource, "compute-db.env")
	resolve(&opts.StorageEnvSource, "storage.env")
	resolve(&opts.ImagedStorageEnvSource, "imaged-storage.env")
	resolve(&opts.RuntimeBasesEnvSource, "runtime-bases.env")
	resolveIfPresent(&opts.BoxAgeKeySource, "box-age-key")
	resolveIfPresent(&opts.ComputeDBRolesSource, "compute-db-roles.env")
	resolve(&opts.FleetAgeKeySource, "fleet.age")
	resolve(&opts.FleetAgeRecipientSource, "fleet.age.pub")
	resolveIfPresent(&opts.RcloneEnvelope, "rclone.conf.age")
	resolveIfPresent(&opts.ArchiveEnvelope, "archive-creds.json.age")
}

func joinManifestHash(path string) (string, error) {
	body, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read manifest for durable join state: %w", err)
	}
	sum := sha256.Sum256(body)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

func joinHostSANs(m *manifest.Manifest, node string) (pki.AltNames, error) {
	for _, host := range m.Fleet.Hosts {
		if host.Name != node {
			continue
		}
		address, _, err := manifest.ParseHostPort(host.Address)
		if err != nil {
			return pki.AltNames{}, fmt.Errorf("manifest host %s endpoint SAN: %w", node, err)
		}
		if ip := net.ParseIP(address); ip != nil {
			return pki.AltNames{IPAddresses: []net.IP{ip}}, nil
		}
		return pki.AltNames{DNSNames: []string{address}}, nil
	}
	return pki.AltNames{}, fmt.Errorf("manifest does not declare host %q", node)
}

func copyTrustBundle(source, destination, hostRole string, extraSANs pki.AltNames, nodeCN string) error {
	if err := pki.ValidateTrustBundleForNode(source, hostRole, extraSANs, nodeCN); err != nil {
		if issuanceErr := pki.ValidateIssuanceMaterial(source, hostRole); issuanceErr != nil {
			return err
		}
		caCert, caKey, issuanceErr := pki.EnsureCA(source, false)
		if issuanceErr != nil {
			return fmt.Errorf("issue trust bundle CA: %w", issuanceErr)
		}
		for _, role := range pki.RolesForBox(hostRole) {
			var issuanceErr error
			if hostRole == roleComputeOnly && pki.RoleUsesNodeIdentity(role) {
				issuanceErr = pki.EnsureLeafWithCNAndSANs(source, role, nodeCN, caCert, caKey, false, extraSANs)
			} else {
				issuanceErr = pki.EnsureLeafWithSANs(source, role, caCert, caKey, false, extraSANs)
			}
			if issuanceErr != nil && !errors.Is(issuanceErr, pki.ErrLeafNotExpiringSoon) {
				return fmt.Errorf("issue trust bundle leaf %s/%s: %w", role.Directory, role.Filename, issuanceErr)
			}
		}
		if err := pki.ValidateTrustBundleForNode(source, hostRole, extraSANs, nodeCN); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Join(destination, "ca"), 0o755); err != nil {
		return err
	}
	caCert, _ := pki.CARoot(source)
	caDest, _ := pki.CARoot(destination)
	if err := copyTrustFile(caCert, caDest, 0o444); err != nil {
		return err
	}
	for _, role := range pki.RolesForBox(hostRole) {
		cert, key := pki.LeafPaths(source, role)
		certDest, keyDest := pki.LeafPaths(destination, role)
		if err := os.MkdirAll(filepath.Dir(certDest), 0o755); err != nil {
			return err
		}
		if err := copyTrustFile(cert, certDest, 0o444); err != nil {
			return err
		}
		if err := copyTrustFile(key, keyDest, 0o400); err != nil {
			return err
		}
	}
	return nil
}

func copyTrustFile(source, destination string, mode os.FileMode) error {
	body, err := os.ReadFile(source)
	if err != nil {
		return fmt.Errorf("read trust file %s: %w", source, err)
	}
	if err := os.WriteFile(destination, body, mode); err != nil {
		return fmt.Errorf("write trust file %s: %w", destination, err)
	}
	return os.Chmod(destination, mode)
}

func overrideJoinHostVars(body []byte, opts *deployJoinOptions) []byte {
	lines := strings.Split(string(body), "\n")
	for i, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "ansible_host:") {
			lines[i] = "ansible_host: " + yamlQuote(opts.SSHHost)
		}
	}
	lines = append(lines,
		"ansible_user: "+yamlQuote(opts.SSHUser),
		"ansible_port: "+strconv.Itoa(opts.SSHPort),
	)
	if opts.StorageDevice != "" {
		lines = append(lines, "faas_storage_device: "+yamlQuote(opts.StorageDevice))
	}
	if opts.FormatStorage {
		lines = append(lines, "faas_storage_format: true")
	}
	if opts.SSHKey != "" {
		lines = append(lines, "ansible_ssh_private_key_file: "+yamlQuote(opts.SSHKey))
	}
	if opts.SSHKnownHostsFile != "" {
		lines = append(lines, "ansible_ssh_common_args: "+yamlQuote("-o UserKnownHostsFile="+opts.SSHKnownHostsFile+" -o StrictHostKeyChecking=yes"))
	}
	return []byte(strings.Join(lines, "\n"))
}

// resolveJoinPrivateAddresses supplies the host facts that a complete-fleet
// preflight would normally gather. Skip mode is used by a fresh workflow
// process, so Ansible's ephemeral fact cache cannot be assumed to exist. The
// stable private names in the signed manifest remain the source of truth: each
// one must resolve to exactly one IPv4 address inside the declared overlay.
// This performs DNS lookups only and never connects to an offline peer.
func resolveJoinPrivateAddresses(
	ctx context.Context,
	m *manifest.Manifest,
	lookup func(context.Context, string, string) ([]net.IP, error),
) (map[string]string, error) {
	_, overlay, err := net.ParseCIDR(strings.TrimSpace(m.Overlay.CIDR))
	if err != nil {
		return nil, fmt.Errorf("overlay CIDR %q: %w", m.Overlay.CIDR, err)
	}

	resolved := make(map[string]string, len(m.Fleet.Hosts))
	for _, host := range m.Fleet.Hosts {
		address, _, err := manifest.ParseHostPort(host.Address)
		if err != nil {
			return nil, fmt.Errorf("host %s: %w", host.Name, err)
		}
		if ip := net.ParseIP(address); ip != nil {
			continue
		}

		ips, err := lookup(ctx, "ip4", address)
		if err != nil {
			return nil, fmt.Errorf("host %s private name %s: %w", host.Name, address, err)
		}
		unique := make(map[string]struct{}, len(ips))
		for _, candidate := range ips {
			ip := candidate.To4()
			if ip == nil {
				continue
			}
			if !overlay.Contains(ip) {
				return nil, fmt.Errorf("host %s private name %s resolved outside overlay %s: %s", host.Name, address, m.Overlay.CIDR, ip)
			}
			unique[ip.String()] = struct{}{}
		}
		if len(unique) != 1 {
			return nil, fmt.Errorf("host %s private name %s resolved to %d distinct IPv4 addresses inside overlay; want exactly 1", host.Name, address, len(unique))
		}
		for ip := range unique {
			resolved[host.Name] = ip
		}
	}
	return resolved, nil
}

func seedJoinPrivateAddressFacts(files []manifestAnsibleFile, addresses map[string]string) {
	for i := range files {
		host := strings.TrimSuffix(filepath.Base(files[i].Path), ".yml")
		if address := addresses[host]; address != "" {
			files[i].Body = append(files[i].Body, []byte(fmt.Sprintf("faas_private_address: %q\n", address))...)
		}
	}
}

func hasComputeDatabaseEnv(path string) bool {
	body, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	seen := map[string]bool{
		"DATABASE_URL":    false,
		"FAAS_VMMD_DBURL": false,
	}
	for _, line := range strings.Split(string(body), "\n") {
		trimmed := strings.TrimSpace(line)
		for key := range seen {
			prefix := key + "="
			if strings.HasPrefix(trimmed, prefix) && len(strings.TrimSpace(strings.TrimPrefix(trimmed, prefix))) > 0 {
				seen[key] = true
			}
		}
	}
	return seen["DATABASE_URL"] && seen["FAAS_VMMD_DBURL"]
}

// validateRuntimeBasesEnv is the controller-side gate for the file that is
// copied to /etc/faas/runtime-bases.env. The Ansible roles repeat the check on
// the host, but rejecting a malformed release artifact here produces a fast,
// provider-neutral error and prevents a partial join from reaching bootstrap.
func validateRuntimeBasesEnv(path string, expected map[string]string) error {
	body, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	required := map[string]string{
		"FAAS_DEPLOY_BASE_REF_MINIMAL":       "minimal",
		"FAAS_DEPLOY_BASE_REF_DEBIAN_PARENT": "debian_parent",
		"FAAS_DEPLOY_BASE_REF_NODE22":        "node22",
		"FAAS_DEPLOY_BASE_REF_PYTHON312":     "python312",
		"FAAS_DEPLOY_BASE_REF_GO124":         "go124",
		"FAAS_DEPLOY_BASE_REF_GO124_ALPINE":  "go124_alpine",
		"FAAS_DEPLOY_BASE_REF_NODE24":        "node24",
		"FAAS_DEPLOY_BASE_REF_PYTHON313":     "python313",
	}
	values := make(map[string]string, len(required))
	for _, line := range strings.Split(string(body), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		if _, ok := required[key]; !ok {
			continue
		}
		if _, duplicate := values[key]; duplicate {
			return fmt.Errorf("duplicate %s entry", key)
		}
		values[key] = strings.TrimSpace(value)
	}
	for envKey, manifestKey := range required {
		value, ok := values[envKey]
		if !ok {
			return fmt.Errorf("missing %s entry", envKey)
		}
		if !isDigestPinnedRuntimeRef(value) {
			return fmt.Errorf("%s must be an OCI reference pinned by @sha256:<64hex>", envKey)
		}
		if len(expected) != 0 && expected[manifestKey] != value {
			return fmt.Errorf("%s does not match release.runtime_base_refs.%s", envKey, manifestKey)
		}
	}
	return nil
}

func isDigestPinnedRuntimeRef(value string) bool {
	marker := "@sha256:"
	at := strings.LastIndex(value, marker)
	if at <= 0 || len(value[at+len(marker):]) != 64 {
		return false
	}
	if strings.ContainsAny(value[:at], "#= \t\r\n") {
		return false
	}
	for _, char := range value[at+len(marker):] {
		if (char < '0' || char > '9') && (char < 'a' || char > 'f') && (char < 'A' || char > 'F') {
			return false
		}
	}
	return true
}

// validateSharedStorageEnv enforces the multi-box storage contract at the
// provider-neutral join boundary. The file is still copied verbatim to both
// hosts; parsing here only prevents a join that would silently run with
// host-local snapshots, stale-cache fallback, or without a shared registry.
// With grants (ADR-20261117190000) the node reaches S3 through secretd, so an
// S3 file may carry no access key at all.
func validateSharedStorageEnv(path string, grants bool) error {
	body, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	values := make(map[string]string)
	seen := make(map[string]bool)
	for _, line := range strings.Split(string(body), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		value = strings.Trim(strings.TrimSpace(value), "\"'")
		values[key] = value
		seen[key] = true
	}
	backend := strings.ToLower(values["FAAS_STORAGE_BACKEND"])
	if !storage.IsRemoteBackendKind(backend) {
		return errors.New("must set FAAS_STORAGE_BACKEND=oci, gcs, or s3")
	}
	fallback := strings.ToLower(values["FAAS_STORAGE_FALLBACK_BACKEND"])
	switch {
	case fallback == "" || fallback == "oci":
	case fallback == "gcs" && backend == "s3":
	default:
		return errors.New("FAAS_STORAGE_FALLBACK_BACKEND must be empty or oci (or gcs with s3)")
	}
	if backend == "oci" || fallback == "oci" {
		if !strings.HasPrefix(values["FAAS_OCI_REGISTRY"], "https://") {
			return errors.New("FAAS_OCI_REGISTRY must use https:// for OCI storage")
		}
	}
	if backend == "s3" {
		// The Ansible gates refuse any key line under grants, so an empty
		// assignment is refused here too rather than read as "no key".
		for _, key := range []string{"FAAS_S3_ACCESS_KEY_ID", "FAAS_S3_SECRET_ACCESS_KEY"} {
			if seen[key] && strings.TrimSpace(values[key]) == "" {
				return fmt.Errorf("%s is set but empty; set the key or remove the line", key)
			}
		}
		pathStyle, _ := strconv.ParseBool(values["FAAS_S3_PATH_STYLE"])
		if err := (storage.S3Config{
			Bucket:          values["FAAS_S3_BUCKET"],
			Endpoint:        values["FAAS_S3_ENDPOINT"],
			Region:          values["FAAS_S3_REGION"],
			AccessKeyID:     values["FAAS_S3_ACCESS_KEY_ID"],
			SecretAccessKey: values["FAAS_S3_SECRET_ACCESS_KEY"],
			PathStyle:       pathStyle,
			Granted:         grants,
		}).Validate(); err != nil {
			return err
		}
		if !strings.HasPrefix(values["FAAS_S3_ENDPOINT"], "https://") {
			return errors.New("FAAS_S3_ENDPOINT must use https:// for shared S3 storage")
		}
	}
	if backend == "gcs" || fallback == "gcs" {
		bucket := strings.TrimSpace(values["FAAS_GCS_BUCKET"])
		if bucket == "" || strings.ContainsAny(bucket, "/ \\") {
			return errors.New("FAAS_GCS_BUCKET must contain a private GCS bucket name")
		}
	}
	if raw := values["FAAS_STORAGE_LOCAL_PREFIXES"]; raw != "" {
		for _, prefix := range strings.Split(raw, ",") {
			prefix = strings.TrimSpace(prefix)
			if !strings.HasSuffix(prefix, "/") {
				prefix += "/"
			}
			if prefix == "snap/" {
				return errors.New("FAAS_STORAGE_LOCAL_PREFIXES must not include snap/")
			}
		}
	}
	if values["FAAS_STORAGE_LOCAL_PREFIXES"] != "none" {
		return errors.New("must set FAAS_STORAGE_LOCAL_PREFIXES=none")
	}
	if values["FAAS_REQUIRE_SHARED_ARTIFACTS"] != "1" {
		return errors.New("must set FAAS_REQUIRE_SHARED_ARTIFACTS=1")
	}
	if values["FAAS_STORAGE_CACHE_SERVE_STALE"] != "0" {
		return errors.New("must set FAAS_STORAGE_CACHE_SERVE_STALE=0")
	}
	if seen["FAAS_STORAGE_CACHE_DIR"] && strings.TrimSpace(values["FAAS_STORAGE_CACHE_DIR"]) == "" {
		return errors.New("FAAS_STORAGE_CACHE_DIR must not be empty; the node-local cache is required for prepositioned wakes")
	}
	if cacheDir := strings.TrimSpace(values["FAAS_STORAGE_CACHE_DIR"]); cacheDir != "" && cacheDir != storage.DefaultRemoteCacheDir {
		return fmt.Errorf("FAAS_STORAGE_CACHE_DIR=%q is not supported by the managed systemd units; use %s", cacheDir, storage.DefaultRemoteCacheDir)
	}
	return nil
}

// joinStorageGrants reports whether the node reaches the shared store
// through secretd grants: --storage-grants, or faas_storage_grants true in
// --ansible-vars-file (what cd-compute and join-fleet pass), so the local
// checks agree with the Ansible gates that read the same variable.
func joinStorageGrants(opts deployJoinOptions) (bool, error) {
	if opts.StorageGrants || opts.AnsibleVarsFile == "" {
		return opts.StorageGrants, nil
	}
	return ansibleVarsStorageGrants(opts.AnsibleVarsFile)
}

func ansibleVarsStorageGrants(path string) (bool, error) {
	body, err := os.ReadFile(path)
	if err != nil {
		return false, fmt.Errorf("--ansible-vars-file: %w", err)
	}
	var vars map[string]any
	if err := yaml.Unmarshal(body, &vars); err != nil {
		return false, fmt.Errorf("--ansible-vars-file: %w", err)
	}
	switch v := vars["faas_storage_grants"].(type) {
	case nil:
		return false, nil
	case bool:
		return v, nil
	case string:
		on, err := strconv.ParseBool(strings.TrimSpace(v))
		if err != nil {
			return false, fmt.Errorf("--ansible-vars-file: faas_storage_grants=%q is not a boolean", v)
		}
		return on, nil
	default:
		return false, fmt.Errorf("--ansible-vars-file: faas_storage_grants must be a boolean")
	}
}

// grantableStorageEnv reports whether imaged can run on grants with the
// storage.env at path: grants are on and the backend is one secretd signs
// for (S3 or GCS). An OCI node keeps its imaged lifecycle login.
func grantableStorageEnv(path string, grants bool) (bool, error) {
	if !grants {
		return false, nil
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	for _, line := range strings.Split(string(body), "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if ok && strings.TrimSpace(key) == "FAAS_STORAGE_BACKEND" {
			backend := strings.ToLower(strings.Trim(strings.TrimSpace(value), "\"'"))
			return backend == "s3" || backend == "gcs", nil
		}
	}
	return false, nil
}

// validateImagedStorageEnv keeps package lifecycle authority in a narrow
// override file. Loading this file after storage.env changes only the OCI
// identity used by imaged; it cannot silently alter registry routing, cache,
// or shared-artifact safety settings for the node.
// validateImagedStorageEnv checks imaged's lifecycle credential file. It holds
// exactly one credential pair that overrides the shared read/write identity for
// imaged alone: the OCI registry login, or an S3 access key pair. Storage
// topology stays in the shared storage.env. Under grants the file may be
// empty: imaged then publishes through secretd grants with no key.
func validateImagedStorageEnv(path string, grants bool) error {
	body, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	allowed := map[string]bool{
		"FAAS_OCI_USERNAME": true, "FAAS_OCI_PASSWORD": true,
		"FAAS_S3_ACCESS_KEY_ID": true, "FAAS_S3_SECRET_ACCESS_KEY": true,
	}
	values := make(map[string]string, 2)
	for _, line := range strings.Split(string(body), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		key, value, ok := strings.Cut(line, "=")
		key = strings.TrimSpace(key)
		if !ok || !allowed[key] {
			return fmt.Errorf("only FAAS_OCI_USERNAME and FAAS_OCI_PASSWORD, or FAAS_S3_ACCESS_KEY_ID and FAAS_S3_SECRET_ACCESS_KEY, assignments are allowed")
		}
		if _, duplicate := values[key]; duplicate {
			return fmt.Errorf("duplicate %s assignment", key)
		}
		values[key] = strings.Trim(strings.TrimSpace(value), "\"'")
	}
	if grants && len(values) == 0 {
		return nil
	}
	pair := []string{"FAAS_OCI_USERNAME", "FAAS_OCI_PASSWORD"}
	_, s3Key := values["FAAS_S3_ACCESS_KEY_ID"]
	_, s3Secret := values["FAAS_S3_SECRET_ACCESS_KEY"]
	if s3Key || s3Secret {
		pair = []string{"FAAS_S3_ACCESS_KEY_ID", "FAAS_S3_SECRET_ACCESS_KEY"}
	}
	if len(values) != 2 {
		return fmt.Errorf("must set exactly one credential pair: %s and %s", pair[0], pair[1])
	}
	for _, key := range pair {
		value := strings.TrimSpace(values[key])
		if value == "" || strings.Contains(value, "__SET_") {
			return fmt.Errorf("must set non-placeholder %s", key)
		}
	}
	return nil
}

func releaseAssetPath(tarballPath, name string) (string, error) {
	candidates := []string{
		filepath.Join(filepath.Dir(tarballPath), name),
		tarballPath + "." + strings.TrimPrefix(name, "release."),
	}
	for _, path := range candidates {
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
			return path, nil
		}
	}
	return "", fmt.Errorf("release tarball is missing %s (tried %s)", name, strings.Join(candidates, ", "))
}

func emitDeployJoinReport(report deployJoinReport, applied bool, jsonOut bool) int {
	report.Applied = applied
	if jsonOut {
		jsonEmit(os.Stdout, report)
		return 0
	}
	state := "plan"
	if applied {
		state = "active"
	} else if report.Prepared {
		state = "prepared"
	}
	_, _ = fmt.Fprintf(os.Stdout, "deploy join-node: %s node=%s release=%s ssh=%s\n", state, report.DatabaseNode, report.ReleaseGitSHA, report.SSHHost)
	for i, step := range report.Steps {
		_, _ = fmt.Fprintf(os.Stdout, "  %d. %s\n", i+1, step)
	}
	for _, timing := range report.Timings {
		_, _ = fmt.Fprintf(os.Stdout, "  timing %s=%dms\n", timing.Phase, timing.DurationMS)
	}
	return 0
}

// joinAgentBaseRef names the agent-base image a release manifest pins, or ""
// when it pins none. The repository is the platform's published agent base
// (images.yml); the digest is what makes the reference immutable.
func joinAgentBaseRef(digest string) string {
	return releaseImageRef("agent-base", digest)
}

// releaseImageRef names ghcr.io/poyrazk/<image> at a digest a release
// manifest pins, or "" when it pins none, which leaves group_vars' pin in
// force.
func releaseImageRef(image, digest string) string {
	digest = strings.TrimPrefix(strings.TrimSpace(digest), "sha256:")
	if digest == "" {
		return ""
	}
	return "ghcr.io/poyrazk/" + image + "@sha256:" + digest
}
