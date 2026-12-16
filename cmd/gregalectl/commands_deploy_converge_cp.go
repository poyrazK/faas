package main

// deploy converge-control-plane (ADR-580) runs the control-plane play of
// deploy/ansible/bootstrap.yml from CD when its inputs changed. Before it,
// control-plane roles (packages, role-rendered drop-ins, Alertmanager,
// Caddy, nftables, PostgreSQL settings) only changed when an operator ran
// `make bootstrap-control-plane` from a workstation, so merged role fixes
// silently never reached production.
//
// It reuses the join pipeline's pieces: the manifest-rendered inventory,
// DNS-resolved private peer addresses (no SSH to compute hosts), and a
// verified known_hosts file. The contract hash covers every input the play
// reads, including the rendered inventory and the operator vars file, so a
// variable-only change converges too. control_plane_converge.yml ends early
// on an unchanged contract and records the hash only after success.
//
// --roles is the host-configuration lane's mode
// (docs/adr/20261018133100-host-configuration-lane.md): only the named
// roles of the control-plane play run, unless the host's operator
// variables or rendered inventory changed since its role record, no role
// may restart PostgreSQL or pgbouncer (faas_stateful_restart_allowed), and
// the playbook records nothing; the lane records the contract and the role
// hashes after its SLO gate.
//
// --roles with --full-release is a full release's mode
// (docs/adr/20261030150000-full-release-converges-changed-roles.md): only
// the named roles run, as in the lane, but they may restart PostgreSQL or
// pgbouncer as a whole-play convergence does, and the playbook records the
// contract. The workflow records the role hashes after it.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/manifest"
)

const controlPlaneConvergePlaybook = "control_plane_converge.yml"

// controlPlaneRoleName is a role directory name under deploy/ansible/roles.
var controlPlaneRoleName = regexp.MustCompile(`^[a-z0-9_]+$`)

type deployConvergeControlPlaneOptions struct {
	ManifestFile      string
	SSHKnownHostsFile string
	SSHUser           string
	SSHKey            string
	AnsibleVarsFile   string
	RepoRoot          string
	// Roles selects the host-configuration lane's mode: converge only these
	// control-plane roles and record nothing. Empty runs the whole play.
	Roles []string
	// FullRelease converges Roles as a full release does: stateful
	// restarts allowed, and the playbook records the contract.
	FullRelease bool
}

type deployConvergeControlPlaneReport struct {
	Host     string `json:"host"`
	Contract string `json:"contract_sha256"`
	// Environment hashes the inputs outside the repository: the rendered
	// inventory and the operator variables. The lane records it with the
	// role hashes, and a later lane run converges every role when it moved.
	Environment string   `json:"environment_sha256"`
	Roles       []string `json:"roles,omitempty"`
	DurationMS  int64    `json:"duration_ms"`
}

func cmdDeployConvergeControlPlane(args []string) int {
	fs := flag.NewFlagSet("deploy converge-control-plane", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	manifestFile := fs.String("manifest-file", "", "signed split-box manifest (required)")
	knownHosts := fs.String("ssh-known-hosts-file", "", "verified known_hosts covering the control-plane host (required)")
	sshUser := fs.String("ssh-user", "root", "SSH user for the control-plane host")
	sshKey := fs.String("ssh-key", "", "SSH private key (default: Ansible's own selection)")
	varsFile := fs.String("ansible-vars-file", "", "control-plane Ansible variables, e.g. prod-vars.yml (required)")
	repoRoot := fs.String("repo-root", "", "repository root containing deploy/ansible (default: detected)")
	roles := fs.String("roles", "", "converge only these comma-separated control-plane roles and record nothing (host-configuration lane)")
	fullRelease := fs.Bool("full-release", false, "with --roles: converge them as a full release does (PostgreSQL and pgbouncer may restart) and record the contract")
	jsonOut := fs.Bool("json", false, "emit structured JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	opts := deployConvergeControlPlaneOptions{
		ManifestFile:      strings.TrimSpace(*manifestFile),
		SSHKnownHostsFile: strings.TrimSpace(*knownHosts),
		SSHUser:           strings.TrimSpace(*sshUser),
		SSHKey:            strings.TrimSpace(*sshKey),
		AnsibleVarsFile:   strings.TrimSpace(*varsFile),
		RepoRoot:          strings.TrimSpace(*repoRoot),
		FullRelease:       *fullRelease,
	}
	if strings.TrimSpace(*roles) != "" {
		opts.Roles = strings.Split(strings.TrimSpace(*roles), ",")
	}
	if err := opts.validate(); err != nil {
		fmt.Fprintf(os.Stderr, "gregalectl deploy converge-control-plane: %v\n", err)
		return 2
	}
	stdout := os.Stdout
	if *jsonOut || jsonOutput {
		// ansible-playbook inherits the process's stdout. Callers redirect
		// the JSON report to a file and parse it, so the play's output goes
		// to stderr until the report is written.
		os.Stdout = os.Stderr
		defer func() { os.Stdout = stdout }()
	}
	report, err := convergeControlPlane(context.Background(), opts)
	if err != nil {
		fmt.Fprintf(os.Stderr, "gregalectl deploy converge-control-plane: %v\n", err)
		return 3
	}
	if *jsonOut || jsonOutput {
		jsonEmit(stdout, report)
		return 0
	}
	_, _ = fmt.Fprintf(os.Stdout, "deploy converge-control-plane: host=%s contract=%s environment=%s roles=%s duration=%dms\n",
		report.Host, report.Contract, report.Environment, strings.Join(report.Roles, ","), report.DurationMS)
	return 0
}

func (o deployConvergeControlPlaneOptions) validate() error {
	for flagName, path := range map[string]string{
		"--manifest-file":        o.ManifestFile,
		"--ssh-known-hosts-file": o.SSHKnownHostsFile,
		"--ansible-vars-file":    o.AnsibleVarsFile,
	} {
		if path == "" {
			return fmt.Errorf("%s is required", flagName)
		}
		if _, err := os.Stat(path); err != nil {
			return fmt.Errorf("%s: %w", flagName, err)
		}
	}
	if o.SSHKey != "" {
		if _, err := os.Stat(o.SSHKey); err != nil {
			return fmt.Errorf("--ssh-key: %w", err)
		}
	}
	if o.SSHUser == "" {
		return errors.New("--ssh-user must not be empty")
	}
	for _, role := range o.Roles {
		if !controlPlaneRoleName.MatchString(role) {
			return fmt.Errorf("--roles: %q is not a role name", role)
		}
	}
	if o.FullRelease && len(o.Roles) == 0 {
		return errors.New("--full-release needs --roles; without it the whole play runs")
	}
	return nil
}

func convergeControlPlane(ctx context.Context, opts deployConvergeControlPlaneOptions) (deployConvergeControlPlaneReport, error) {
	started := time.Now()
	var report deployConvergeControlPlaneReport
	if opts.RepoRoot == "" {
		opts.RepoRoot = defaultRepoRoot()
	}
	ansibleDir := filepath.Join(opts.RepoRoot, "deploy/ansible")
	if _, err := os.Stat(filepath.Join(ansibleDir, controlPlaneConvergePlaybook)); err != nil {
		return report, fmt.Errorf("repository has no %s: %w", controlPlaneConvergePlaybook, err)
	}

	m, err := manifest.Load(opts.ManifestFile)
	if err != nil {
		return report, err
	}
	controlPlane, err := soleControlPlaneHost(m)
	if err != nil {
		return report, err
	}
	report.Host = controlPlane.Name

	tempRoot, err := os.MkdirTemp("", "gregale-cp-converge-")
	if err != nil {
		return report, fmt.Errorf("create temporary inventory: %w", err)
	}
	defer func() { _ = os.RemoveAll(tempRoot) }()

	// Only the control plane is contacted, so its key is the one that must
	// be verified; peers are reached through DNS, not SSH.
	cpOnly := *m
	cpOnly.Fleet.Hosts = []manifest.Host{controlPlane}
	if err := requireFleetKnownHosts(opts.SSHKnownHostsFile, &cpOnly, "", "", 0); err != nil {
		return report, err
	}

	files, err := renderManifestAnsibleFiles(m, tempRoot)
	if err != nil {
		return report, fmt.Errorf("render temporary inventory: %w", err)
	}
	privateAddresses, err := resolveJoinPrivateAddresses(ctx, m, joinPrivateAddressLookup)
	if err != nil {
		return report, fmt.Errorf("resolve fleet private addresses: %w", err)
	}
	seedJoinPrivateAddressFacts(files, privateAddresses)
	for _, file := range files {
		if err := writeGeneratedAnsibleFile(file.Path, file.Body, true); err != nil {
			return report, fmt.Errorf("write temporary inventory: %w", err)
		}
	}

	report.Contract, err = controlPlaneBootstrapContractHash(ansibleDir, tempRoot, files, opts.AnsibleVarsFile)
	if err != nil {
		return report, err
	}
	report.Environment, err = controlPlaneEnvironmentHash(tempRoot, files, opts.AnsibleVarsFile)
	if err != nil {
		return report, err
	}
	if len(opts.Roles) > 0 {
		if err := requireControlPlaneRoles(ansibleDir, opts.Roles); err != nil {
			return report, err
		}
		report.Roles = append([]string(nil), opts.Roles...)
	}
	convergeVars := map[string]any{
		"faas_cp_bootstrap_contract_sha256": report.Contract,
		// The deploy stage restarts and verifies every FaaS daemon after it
		// activates the release. Converging first must not restart them on
		// the outgoing binaries against already-staged new configuration.
		"faas_join_defer_service_handlers": true,
		// fleet_verify's doctor runs the host's installed gregalectl, which
		// during convergence is still the outgoing release: the candidate is
		// uploaded and activated after this play. production-us rc.239/240:
		// that old doctor failed every convergence on a finding the
		// candidate release had already fixed. Release drift is verified
		// after activation; node_join.yml skips this doctor pass the same way.
		"faas_verify_run_doctor": false,
		// The sandbox preset images the release was built with, when its
		// manifest pins them; empty leaves group_vars' pins in force
		// (group_vars/control_plane/sandbox_presets.yml).
		"faas_release_sandbox_code_interpreter_image": releaseImageRef("sandbox-code-interpreter", m.Release.SandboxCodeInterpreterDigest),
		"faas_release_sandbox_ubuntu_image":           releaseImageRef("sandbox-ubuntu", m.Release.SandboxUbuntuDigest),
	}
	if len(opts.Roles) > 0 {
		convergeVars["faas_cp_converge_roles_requested"] = opts.Roles
		convergeVars["faas_cp_environment_sha256"] = report.Environment
	}
	switch {
	case len(opts.Roles) > 0 && opts.FullRelease:
		// A full release restarts PostgreSQL when a role needs it, as the
		// whole play does, and records the contract like it.
		convergeVars["faas_cp_full_release"] = true
	case len(opts.Roles) > 0:
		convergeVars["faas_cp_record_contract"] = false
		// The lane never restarts PostgreSQL or pgbouncer: the roles that
		// can report the change in check mode and fail the run instead.
		convergeVars["faas_stateful_restart_allowed"] = false
	}
	convergeVarsPath := filepath.Join(tempRoot, "converge-vars.json")
	body, err := json.Marshal(convergeVars)
	if err != nil {
		return report, fmt.Errorf("encode converge variables: %w", err)
	}
	if err := os.WriteFile(convergeVarsPath, body, 0o600); err != nil {
		return report, fmt.Errorf("write converge variables: %w", err)
	}

	args := []string{
		"-i", filepath.Join(tempRoot, "inventory", "hosts.ini"),
		"--ssh-common-args", "-o UserKnownHostsFile=" + opts.SSHKnownHostsFile + " -o StrictHostKeyChecking=yes",
		"--user", opts.SSHUser,
	}
	if opts.SSHKey != "" {
		args = append(args, "--private-key", opts.SSHKey)
	}
	args = append(args,
		"-e", "@"+opts.AnsibleVarsFile,
		"-e", "@"+convergeVarsPath,
		"--limit", "control_plane",
		filepath.Join(ansibleDir, controlPlaneConvergePlaybook),
	)
	if err := ansiblePlaybookRunner(ctx, ansibleDir, args); err != nil {
		return report, fmt.Errorf("control-plane convergence: %w", err)
	}
	report.DurationMS = time.Since(started).Milliseconds()
	return report, nil
}

// requireControlPlaneRoles refuses a role the control-plane play does not
// run: bootstrap.yml would skip it silently and the lane would record it as
// converged.
func requireControlPlaneRoles(ansibleDir string, roles []string) error {
	body, err := os.ReadFile(filepath.Join(ansibleDir, "bootstrap.yml"))
	if err != nil {
		return fmt.Errorf("read control-plane bootstrap playbook: %w", err)
	}
	_, known, err := bootstrapPlayContract(body, "control_plane")
	if err != nil {
		return fmt.Errorf("select control-plane bootstrap contract: %w", err)
	}
	for _, role := range roles {
		if i := sort.SearchStrings(known, role); i == len(known) || known[i] != role {
			return fmt.Errorf("--roles: the control-plane play does not run role %q", role)
		}
	}
	return nil
}

// controlPlaneEnvironmentHash covers the convergence inputs that are not
// repository content: the manifest-rendered inventory and the operator vars
// file. The host-configuration lane records it with the role hashes, and
// the compute join folds it into the compute bootstrap contract. An empty
// varsFile (a join without operator vars) hashes as empty vars.
func controlPlaneEnvironmentHash(inventoryRoot string, inventory []manifestAnsibleFile, varsFile string) (string, error) {
	hash := sha256.New()
	writeField := func(name string, body []byte) {
		_, _ = io.WriteString(hash, name)
		_, _ = hash.Write([]byte{0})
		_, _ = hash.Write(body)
		_, _ = hash.Write([]byte{0})
	}
	rendered := append([]manifestAnsibleFile(nil), inventory...)
	sort.Slice(rendered, func(i, j int) bool { return rendered[i].Path < rendered[j].Path })
	for _, file := range rendered {
		rel, err := filepath.Rel(inventoryRoot, file.Path)
		if err != nil {
			return "", fmt.Errorf("relativize rendered inventory %s: %w", file.Path, err)
		}
		writeField("rendered/"+filepath.ToSlash(rel), file.Body)
	}
	var vars []byte
	if varsFile != "" {
		var err error
		if vars, err = operatorVarsForHash(varsFile); err != nil {
			return "", err
		}
	}
	writeField("operator-vars", vars)
	return "sha256:" + hex.EncodeToString(hash.Sum(nil)), nil
}

// operatorVarsPlaceholder stands in for the vars file's own directory in
// the hashes below.
const operatorVarsPlaceholder = "${operator_vars_dir}/"

// operatorVarsForHash returns the operator vars file as the contract and
// environment hashes see it: CD stages files next to it (the seal-domain
// keys, scripts/ci/seal_domain_vars.sh) and names them by absolute path, so
// the runner's temporary directory and the job's work directory reached the
// hashes. The control plane has two runners and the full release and the
// host-configuration lane use different work directories, so a deploy that
// landed elsewhere than the last one saw a moved environment and converged
// every role (rc.343, rc.344: 22 to 30 minutes instead of the changed
// roles). The directory is not an input: the staged files' content is, and
// it reaches the hashes through the recipients the script writes beside
// them (docs/adr/20261115120000-full-release-converge-speed.md).
func operatorVarsForHash(varsFile string) ([]byte, error) {
	vars, err := os.ReadFile(varsFile)
	if err != nil {
		return nil, fmt.Errorf("read Ansible variables: %w", err)
	}
	dir, err := filepath.Abs(filepath.Dir(varsFile))
	if err != nil {
		return nil, fmt.Errorf("resolve Ansible variables directory: %w", err)
	}
	prefix := filepath.ToSlash(filepath.Clean(dir))
	if prefix == "/" {
		return vars, nil
	}
	return bytes.ReplaceAll(vars, []byte(prefix+"/"), []byte(operatorVarsPlaceholder)), nil
}

func soleControlPlaneHost(m *manifest.Manifest) (manifest.Host, error) {
	var found []manifest.Host
	for _, host := range m.Fleet.Hosts {
		if host.Role == roleControlPlane {
			found = append(found, host)
		}
	}
	if len(found) != 1 {
		return manifest.Host{}, fmt.Errorf("manifest declares %d control-plane hosts; want exactly 1", len(found))
	}
	return found[0], nil
}

// controlPlaneBootstrapContractHash covers every input the control-plane
// play reads: its plays and roles, the shared task libraries, the Ansible
// configuration and collection pins, the manifest-rendered inventory
// (relative paths, so the temporary directory does not change the hash),
// and the operator vars file. The release itself is not an input; release
// activation stays with the deploy stage.
func controlPlaneBootstrapContractHash(ansibleDir, inventoryRoot string, inventory []manifestAnsibleFile, varsFile string) (string, error) {
	bootstrapBody, err := os.ReadFile(filepath.Join(ansibleDir, "bootstrap.yml"))
	if err != nil {
		return "", fmt.Errorf("read control-plane bootstrap playbook: %w", err)
	}
	plays, roleNames, err := bootstrapPlayContract(bootstrapBody, "control_plane")
	if err != nil {
		return "", fmt.Errorf("select control-plane bootstrap contract: %w", err)
	}
	roots := append([]string{controlPlaneConvergePlaybook, "ansible.cfg", "requirements.yml"}, bootstrapSharedContractRoots("control_plane")...)
	for _, roleName := range roleNames {
		roots = append(roots, filepath.Join("roles", roleName))
	}
	paths, err := ansibleContractFiles(ansibleDir, roots)
	if err != nil {
		return "", err
	}

	hash := sha256.New()
	writeField := func(name string, body []byte) {
		_, _ = io.WriteString(hash, name)
		_, _ = hash.Write([]byte{0})
		_, _ = hash.Write(body)
		_, _ = hash.Write([]byte{0})
	}
	writeField("bootstrap.control_plane.yml", plays)
	for _, path := range paths {
		body, readErr := os.ReadFile(path)
		if readErr != nil {
			return "", fmt.Errorf("read control-plane contract input %s: %w", path, readErr)
		}
		rel, relErr := filepath.Rel(ansibleDir, path)
		if relErr != nil {
			return "", fmt.Errorf("relativize control-plane contract input %s: %w", path, relErr)
		}
		writeField(filepath.ToSlash(rel), body)
	}
	rendered := append([]manifestAnsibleFile(nil), inventory...)
	sort.Slice(rendered, func(i, j int) bool { return rendered[i].Path < rendered[j].Path })
	for _, file := range rendered {
		rel, relErr := filepath.Rel(inventoryRoot, file.Path)
		if relErr != nil {
			return "", fmt.Errorf("relativize rendered inventory %s: %w", file.Path, relErr)
		}
		writeField("rendered/"+filepath.ToSlash(rel), file.Body)
	}
	vars, err := operatorVarsForHash(varsFile)
	if err != nil {
		return "", err
	}
	writeField("operator-vars", vars)
	return "sha256:" + hex.EncodeToString(hash.Sum(nil)), nil
}
