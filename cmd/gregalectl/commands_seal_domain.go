package main

// ADR 20261022111812: seal domains. One age identity per reading service;
// writers hold only public recipients.

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/sealdomain"
	"github.com/onebox-faas/faas/pkg/sealdomain/sealmigrate"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/state"
)

const dispatchSealDomain = "seal-domain"

func cmdSealDomain(args []string) int {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		PrintUsage(os.Stderr, "usage: gregalectl seal-domain <init|verify|migrate> --domain NAME [flags]", dispatchSealDomain)
		return 0
	}
	var err error
	switch args[0] {
	case "init":
		err = runSealDomainInit(args[1:])
	case "verify":
		err = runSealDomainVerify(args[1:])
	case "migrate":
		err = runSealDomainMigrate(args[1:])
	default:
		fmt.Fprintf(os.Stderr, "gregalectl seal-domain: unknown subcommand %q\n", args[0])
		return 2
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "gregalectl seal-domain %s: %v\n", args[0], err)
		return 3
	}
	return 0
}

func parseSealDomainFlag(name string) (sealdomain.Domain, error) {
	if name == "" {
		return "", errors.New("--domain is required")
	}
	d, err := sealdomain.Parse(name)
	if err != nil {
		return "", err
	}
	if spec, _ := sealdomain.Lookup(d); spec.Dedicated {
		return "", fmt.Errorf("domain %s keeps its dedicated identity and is not managed here", d)
	}
	return d, nil
}

// runSealDomainInit writes a new domain identity and its recipient. It runs
// offline, on the operator's machine: the seal_domains role stages the
// files on the nodes that run the domain's readers.
func runSealDomainInit(args []string) error {
	fs := flag.NewFlagSet("seal-domain init", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	domainName := fs.String("domain", "", "seal domain to create")
	dir := fs.String("dir", sealdomain.DefaultDir, "directory for <domain>.age and <domain>.age.pub")
	force := fs.Bool("force", false, "replace an existing identity (requires a complete migrate before readers drop the old one)")
	kindName := fs.String("kind", string(agekey.Hybrid), "key kind: pq (ML-KEM-768 + X25519, ADR-20261203090749) or classic (X25519, for a domain whose writers still seal to the fleet recipient too)")
	jsonOut := fs.Bool("json", false, "emit JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("unexpected positional argument")
	}
	d, err := parseSealDomainFlag(*domainName)
	if err != nil {
		return err
	}
	kind, err := agekey.ParseKind(*kindName)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(*dir, 0o700); err != nil {
		return err
	}
	keyPath, pubPath := sealdomain.IdentityPath(*dir, d), sealdomain.RecipientPath(*dir, d)
	if !*force {
		if _, err := os.Stat(keyPath); err == nil {
			return fmt.Errorf("%s already exists (use --force only for a coordinated domain rotation)", keyPath)
		}
	}
	id, err := agekey.Generate(kind)
	if err != nil {
		return err
	}
	if err := secretbox.WriteHostKeyAtPath(keyPath, id); err != nil {
		return err
	}
	if err := secretbox.WriteRecipientFile(pubPath, id); err != nil {
		return err
	}
	report := map[string]string{"domain": string(d), "kind": string(kind), "identity_path": keyPath, "recipient_path": pubPath, "recipient": id.Recipient().String()}
	if *jsonOut || jsonOutput {
		return json.NewEncoder(osStdout).Encode(report)
	}
	PrintOK(osStdout, "Seal domain %s %s identity written to %s; recipient %s\n", d, kind, keyPath, id.Recipient())
	return nil
}

type sealDomainVerifyReport struct {
	Domain         sealdomain.Domain `json:"domain"`
	Kind           agekey.Kind       `json:"kind,omitempty"`
	Recipient      string            `json:"recipient"`
	ProbeWritten   bool              `json:"probe_written"`
	ProbePublished bool              `json:"probe_published"`
	Ready          bool              `json:"ready"`
}

// runSealDomainVerify proves that this node's staged identity opens the
// domain's probe. With --publish it first writes the probe when none exists
// (the first node to stage a new domain); a probe sealed to another
// recipient always fails, because writers would then seal to a key this
// node cannot open.
func runSealDomainVerify(args []string) error {
	fs := flag.NewFlagSet("seal-domain verify", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	domainName := fs.String("domain", "", "seal domain to verify")
	dir := fs.String("dir", sealdomain.DefaultDir, "directory holding <domain>.age")
	publish := fs.Bool("publish", false, "write the probe when the domain has none yet, or move it to this node's identity during a key rotation")
	dsn := fs.String("pg-dsn", "", "PostgreSQL DSN")
	dbEnv := fs.String("db-env", "", "systemd env file containing DATABASE_URL")
	metricsFile := fs.String("metrics-file", "", "optional node_exporter textfile output")
	recipientOnly := fs.Bool("recipient-only", false, "check the staged <domain>.age.pub against the published probe; needs no identity")
	writes := fs.String("writes", "", "with --recipient-only: the writers' write mode (empty for auto, fleet, dual or domain); a post-quantum recipient needs domain or fleet (ADR-20261203090749)")
	jsonOut := fs.Bool("json", false, "emit JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	d, err := parseSealDomainFlag(*domainName)
	if err != nil {
		return err
	}
	var writeMode *sealdomain.WriteMode
	if flagWasSet(fs, "writes") {
		if !*recipientOnly {
			return errors.New("--writes applies to --recipient-only")
		}
		mode, err := sealdomain.ParseWriteMode(*writes)
		if err != nil {
			return err
		}
		writeMode = &mode
	}
	if *recipientOnly {
		return verifySealDomainRecipient(d, *dir, *dsn, *dbEnv, writeMode, *jsonOut || jsonOutput)
	}
	report := sealDomainVerifyReport{Domain: d}
	fail := func(err error) error {
		_ = writeSealDomainMetric(*metricsFile, d, false)
		return err
	}
	id, err := secretbox.LoadHostKey(sealdomain.IdentityPath(*dir, d))
	if err != nil {
		return fail(err)
	}
	report.Kind, report.Recipient = id.Kind(), id.Recipient().String()
	probeKey := sealdomain.ProbeKey(d, id.Kind())
	pool, err := openFleetSealPool(*dsn, *dbEnv)
	if err != nil {
		return fail(err)
	}
	defer pool.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	store := state.NewPgStore(pool)
	probe, err := store.LoadSealDomainProbe(ctx, probeKey)
	if errors.Is(err, state.ErrNotFound) && *publish {
		if err := mayPublishFirstProbeOfKind(ctx, store, d, *dir, id); err != nil {
			return fail(err)
		}
		blob, sealErr := sealdomain.SealProbe(d, id.Recipient())
		if sealErr != nil {
			return fail(sealErr)
		}
		if err := store.UpsertSealDomainProbe(ctx, probeKey, report.Recipient, blob); err != nil {
			return fail(err)
		}
		report.ProbeWritten = true
		probe, err = store.LoadSealDomainProbe(ctx, probeKey)
	}
	if err != nil {
		return fail(fmt.Errorf("load %s probe: %w", d, err))
	}
	if probe.Recipient != report.Recipient && *publish {
		moved, rotateErr := rotateSealDomainProbe(ctx, store, d, *dir, id, probe)
		if rotateErr != nil {
			return fail(rotateErr)
		}
		if moved {
			report.ProbeWritten = true
			if probe, err = store.LoadSealDomainProbe(ctx, probeKey); err != nil {
				return fail(fmt.Errorf("load %s probe: %w", d, err))
			}
		}
	}
	report.ProbePublished = true
	if probe.Recipient != report.Recipient {
		err := fmt.Errorf("the %s %s probe is sealed to %s but this node stages %s", d, id.Kind(), probe.Recipient, report.Recipient)
		if id.Kind() == agekey.Hybrid {
			// Only a previous hybrid identity moves a hybrid probe. A probe
			// left by an abandoned move to a post-quantum key has none.
			err = fmt.Errorf("%w; if it is left from an abandoned move to a post-quantum key that no writer seals to, delete the %s seal_domain_probe row and publish again (docs/runbooks/seal-domain-key-escrow.md)", err, probeKey)
		}
		return fail(err)
	}
	if err := sealdomain.OpenProbe(d, []*agekey.Identity{id}, probe.SealedBlob); err != nil {
		return fail(err)
	}
	report.Ready = true
	if err := writeSealDomainMetric(*metricsFile, d, true); err != nil {
		return err
	}
	if *jsonOut || jsonOutput {
		return json.NewEncoder(osStdout).Encode(report)
	}
	PrintOK(osStdout, "Seal domain %s ready: %s recipient %s, probe verified\n", d, report.Kind, report.Recipient)
	return nil
}

// mayPublishFirstProbeOfKind decides whether id may write the first probe of
// its kind. A classical probe, or a hybrid one for a domain with no probe at
// all, is the first reader staging a new domain, as before. A domain that
// already has a classical probe moves to a hybrid key by rotation
// (ADR-20261203090749 §2): only a node that stages the classical identity as
// <domain>.age.previous, and proves it opens the classical probe, may publish
// the hybrid one, so a reader staged with an unrelated pair cannot redirect
// writers once they switch.
func mayPublishFirstProbeOfKind(ctx context.Context, store *state.PgStore, d sealdomain.Domain, dir string, id *agekey.Identity) error {
	if id.Kind() != agekey.Hybrid {
		return nil
	}
	classic, err := store.LoadSealDomainProbe(ctx, sealdomain.ProbeKey(d, agekey.Classic))
	if errors.Is(err, state.ErrNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("load the classical %s probe: %w", d, err)
	}
	path := sealdomain.PreviousIdentityPath(dir, d)
	previous, err := secretbox.LoadHostKey(path)
	if errors.Is(err, secretbox.ErrHostKeyNotFound) {
		return fmt.Errorf("the %s domain has a classical probe: stage its classical identity as %s to publish the post-quantum probe (ADR-20261203090749 §2)", d, path)
	}
	if err != nil {
		return fmt.Errorf("load the previous %s identity: %w", d, err)
	}
	if previous.Recipient().String() != classic.Recipient {
		return fmt.Errorf("%s is not the identity the classical %s probe is sealed to (%s)", path, d, classic.Recipient)
	}
	if err := sealdomain.OpenProbe(d, []*agekey.Identity{previous}, classic.SealedBlob); err != nil {
		return fmt.Errorf("the previous %s identity does not open the classical probe: %w", d, err)
	}
	return nil
}

// rotateSealDomainProbe moves the domain's probe to id during a key rotation:
// when this node holds <domain>.age.previous, the probe names that previous
// identity's recipient, and the previous identity opens it, the probe is
// sealed again to id. The node proves it held the old key, so a reader
// staged with an unrelated pair cannot redirect writers. It reports whether
// it wrote the probe.
func rotateSealDomainProbe(ctx context.Context, store *state.PgStore, d sealdomain.Domain, dir string, id *agekey.Identity, probe state.SealDomainProbe) (bool, error) {
	previous, err := secretbox.LoadHostKey(sealdomain.IdentityPath(dir, d) + ".previous")
	if errors.Is(err, secretbox.ErrHostKeyNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("load the previous %s identity: %w", d, err)
	}
	if previous.Recipient().String() != probe.Recipient {
		return false, nil
	}
	if err := sealdomain.OpenProbe(d, []*agekey.Identity{previous}, probe.SealedBlob); err != nil {
		return false, fmt.Errorf("the previous %s identity does not open the probe: %w", d, err)
	}
	blob, err := sealdomain.SealProbe(d, id.Recipient())
	if err != nil {
		return false, err
	}
	if err := store.UpsertSealDomainProbe(ctx, sealdomain.ProbeKey(d, id.Kind()), id.Recipient().String(), blob); err != nil {
		return false, err
	}
	return true, nil
}

// verifySealDomainRecipient checks that the public recipient staged for a
// domain's writers is the one its readers published the probe with. A
// mismatch means writers would seal to a key no reader holds, for example a
// recipient pasted from another pair. Before any reader has published the
// probe there is nothing to compare: the report says so and the check passes.
func verifySealDomainRecipient(d sealdomain.Domain, dir, dsn, dbEnv string, writeMode *sealdomain.WriteMode, jsonOut bool) error {
	r, err := secretbox.LoadRecipient(sealdomain.IdentityPath(dir, d) + ".pub")
	if err != nil {
		return fmt.Errorf("load %s recipient: %w", d, err)
	}
	if err := checkRecipientWriteMode(d, r, writeMode); err != nil {
		return err
	}
	report := sealDomainVerifyReport{Domain: d, Kind: r.Kind(), Recipient: r.String()}
	pool, err := openFleetSealPool(dsn, dbEnv)
	if err != nil {
		return err
	}
	defer pool.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	probe, err := state.NewPgStore(pool).LoadSealDomainProbe(ctx, sealdomain.ProbeKey(d, r.Kind()))
	switch {
	case errors.Is(err, state.ErrNotFound):
	case err != nil:
		return fmt.Errorf("load %s probe: %w", d, err)
	case probe.Recipient != report.Recipient:
		return fmt.Errorf("the %s recipient staged here is %s, but readers published the probe with %s: writers would seal to a key no reader holds", d, report.Recipient, probe.Recipient)
	default:
		report.ProbePublished, report.Ready = true, true
	}
	if jsonOut {
		return json.NewEncoder(osStdout).Encode(report)
	}
	if !report.ProbePublished {
		PrintOK(osStdout, "Seal domain %s recipient %s staged; no reader has published the probe yet\n", d, report.Recipient)
		return nil
	}
	PrintOK(osStdout, "Seal domain %s recipient %s matches the published probe\n", d, report.Recipient)
	return nil
}

// checkRecipientWriteMode refuses a post-quantum domain recipient for writers
// that also seal to the fleet recipient (write mode auto or dual). The fleet
// recipient is classical, age refuses to seal one value to both kinds, and
// every such writer would fail its boot (ADR-20261203090749 §2). A nil mode
// means the caller did not say, which keeps the old behavior.
func checkRecipientWriteMode(d sealdomain.Domain, r *agekey.Recipient, mode *sealdomain.WriteMode) error {
	if mode == nil || r.Kind() != agekey.Hybrid {
		return nil
	}
	switch *mode {
	case sealdomain.WriteDomain, sealdomain.WriteFleet:
		return nil
	}
	name := string(*mode)
	if name == "" {
		name = "auto"
	}
	return fmt.Errorf("the %s recipient is post-quantum but its writers use write mode %s, which also seals to the classical fleet recipient; "+
		"age refuses to seal one value to both kinds, so every writer would fail its boot. Move the writers to write mode domain first, "+
		"or stage a classical key (seal-domain init --kind classic)", d, name)
}

// flagWasSet reports whether name was given on the command line.
func flagWasSet(fs *flag.FlagSet, name string) bool {
	set := false
	fs.Visit(func(f *flag.Flag) { set = set || f.Name == name })
	return set
}

// runSealDomainMigrate re-seals a domain's stored envelopes (ADR
// 20261022111812, step 3). For outbound it re-seals every credential to
// the domain alone, so it refuses to run until the operator states that
// every outboundd holds the domain identity. For source it writes the
// sealed copy of webhook secrets stored only in plaintext. With --check it
// writes nothing and fails while a value still opens with the fleet or host
// identity (step 4's precondition).
func runSealDomainMigrate(args []string) error {
	fs := flag.NewFlagSet("seal-domain migrate", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	domainName := fs.String("domain", "", "seal domain to migrate (outbound, runtime, source, build, edge, alerting, storage, control, delivery, account or consumer)")
	dir := fs.String("dir", sealdomain.DefaultDir, "directory holding <domain>.age")
	fleetKey := fs.String("fleet-key", secretbox.DefaultFleetKeyPath, "fleet.age identity (its .previous twin is loaded when present)")
	hostKey := fs.String("host-key", secretbox.DefaultHostKeyPath, "host.age identity for legacy rows (optional)")
	readersVerified := fs.Bool("readers-verified", false, "every reader of the domain verified its identity (gregalectl seal-domain verify) and the previous release left the rollback window")
	dsn := fs.String("pg-dsn", "", "PostgreSQL DSN (default: FAAS_PG_DSN, DATABASE_URL, or deploy env)")
	dbEnv := fs.String("db-env", "", "systemd env file containing DATABASE_URL")
	bindAccounts := fs.Bool("bind-accounts", false, "runtime only: re-seal every stored runtime secret bound to the account that owns it (ADR-20261023173624)")
	runtimeSigningKey := fs.String("runtime-signing-key", "", "runtime only: apid's runtime secret signing key; signs what this re-seals (ADR 20261028161502)")
	check := fs.Bool("check", false, "every domain but account: write nothing, and fail while a value still opens with the fleet or host identity (run before its readers drop them)")
	previous := fs.Bool("previous", false, "with --check: also fail while a value opens with <domain>.age.previous (run before readers drop it, e.g. the classical identity after a move to a hybrid key, ADR-20261203090749)")
	metricsFile := fs.String("metrics-file", "", "with --check --previous: node_exporter textfile for faas_seal_domain_classical_envelopes while a hybrid domain identity replaces a classical one (removed otherwise)")
	jsonOut := fs.Bool("json", false, "emit JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	d, err := parseSealDomainFlag(*domainName)
	if err != nil {
		return err
	}
	if *check {
		switch d {
		case sealdomain.Outbound, sealdomain.Storage, sealdomain.Alerting, sealdomain.Source, sealdomain.Build, sealdomain.Runtime,
			sealdomain.Edge, sealdomain.Delivery, sealdomain.Control, sealdomain.Consumer:
		default:
			return errors.New("--check applies to --domain outbound, storage, alerting, source, build, runtime, edge, delivery, control and consumer only in this release")
		}
		if *metricsFile != "" && !*previous {
			return errors.New("--metrics-file applies to --check --previous only")
		}
		return runSealDomainCheck(sealDomainCheckOptions{
			dsn: *dsn, dbEnv: *dbEnv, domain: d, dir: *dir, fleetKey: *fleetKey, hostKey: *hostKey,
			previous: *previous, metricsFile: *metricsFile, jsonOut: *jsonOut || jsonOutput,
		})
	}
	if *previous || *metricsFile != "" {
		return errors.New("--previous and --metrics-file apply to --check only")
	}
	if *runtimeSigningKey != "" && d != sealdomain.Runtime {
		return errors.New("--runtime-signing-key applies to --domain runtime only")
	}
	if *bindAccounts {
		if d != sealdomain.Runtime {
			return errors.New("--bind-accounts applies to --domain runtime only")
		}
		if !*readersVerified {
			return errors.New("bound runtime secrets open only on a vmmd that checks bindings, and the pass re-seals them to the runtime domain alone; pass --readers-verified once every vmmd runs a release that checks account bindings, reports faas_seal_domain_loaded{domain=\"runtime\"} 1, and the previous release left the rollback window")
		}
		return runRuntimeBindingPass(*dsn, *dbEnv, *dir, *fleetKey, *hostKey, *runtimeSigningKey, *jsonOut || jsonOutput)
	}
	switch d {
	case sealdomain.Outbound, sealdomain.Runtime, sealdomain.Source, sealdomain.Build, sealdomain.Edge, sealdomain.Alerting, sealdomain.Storage, sealdomain.Control, sealdomain.Delivery, sealdomain.Account, sealdomain.Consumer:
	default:
		return fmt.Errorf("domain %s is not wired in this release; only outbound, runtime, source, build, edge, alerting, storage, control, delivery, account and consumer migrate", d)
	}
	fleet, err := secretbox.LoadHostKey(*fleetKey)
	if err != nil {
		return fmt.Errorf("load fleet identity: %w", err)
	}
	pool, err := openFleetSealPool(*dsn, *dbEnv)
	if err != nil {
		return err
	}
	defer pool.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	if err := db.MigrateUp(ctx, pool); err != nil {
		return fmt.Errorf("apply schema before seal-domain migration: %w", err)
	}
	store := state.NewPgStore(pool)
	uninstall, err := installResealSigner(ctx, *runtimeSigningKey, store)
	if err != nil {
		return err
	}
	defer uninstall()
	var report sealmigrate.MigrationReport
	switch d {
	case sealdomain.Build:
		if !*readersVerified {
			return errors.New("re-sealed registry passwords no longer open with the fleet identity; pass --readers-verified once every imaged reports faas_seal_domain_loaded{domain=\"build\"} 1 and the previous release left the rollback window")
		}
		report, err = migrateDomain(ctx, store, d, *dir, *fleetKey, *hostKey)
	case sealdomain.Control:
		if !*readersVerified {
			return errors.New("the re-sealed cluster signing key no longer opens with the fleet identity: a schedd without the control identity cannot mint internal tokens, and fleet-seal verify fails on that node; pass --readers-verified once every schedd on both node roles reports faas_seal_domain_loaded{domain=\"control\"} 1 and the previous release left the rollback window")
		}
		report, err = migrateDomain(ctx, store, d, *dir, *fleetKey, *hostKey)
	case sealdomain.Account:
		if !*readersVerified {
			return errors.New("re-sealed TOTP secrets, inbound webhook secrets, billing keys, workflow plans, PagerDuty acknowledgement secrets, GitLab, Slack and Linear credentials, product email values and managed realtime credentials no longer open with the fleet identity: an apid without the account identity cannot sign customers in with MFA; pass --readers-verified once every apid reports faas_seal_domain_loaded{domain=\"account\"} 1, every clone worker logs the identity loaded, and the previous release left the rollback window")
		}
		report, err = migrateDomain(ctx, store, d, *dir, *fleetKey, *hostKey)
	case sealdomain.Delivery:
		if !*readersVerified {
			return errors.New("re-sealed webhook secrets, commit-source connections and execution payloads no longer open with the fleet identity: a schedd without the delivery identity stops delivering them; pass --readers-verified once every schedd on both node roles reports faas_seal_domain_loaded{domain=\"delivery\"} 1 and the previous release left the rollback window")
		}
		report, err = migrateDomain(ctx, store, d, *dir, *fleetKey, *hostKey)
	case sealdomain.Storage:
		if !*readersVerified {
			return errors.New("re-sealed S3 credentials no longer open with the fleet identity, and an s3-gatewayd without the storage identity refuses to start over them; pass --readers-verified once every s3-gatewayd reports faas_seal_domain_loaded{domain=\"storage\"} 1 and the previous release left the rollback window")
		}
		report, err = migrateDomain(ctx, store, d, *dir, *fleetKey, *hostKey)
	case sealdomain.Alerting:
		if !*readersVerified {
			return errors.New("re-sealed alert secrets, channel destinations and MCP readiness keys no longer open with the fleet identity; pass --readers-verified once every meterd reports faas_seal_domain_loaded{domain=\"alerting\"} 1 and the previous release left the rollback window")
		}
		report, err = migrateDomain(ctx, store, d, *dir, *fleetKey, *hostKey)
	case sealdomain.Edge:
		if !*readersVerified {
			return errors.New("re-sealed basic-auth credentials and log drain headers no longer open with the fleet identity; pass --readers-verified once every gatewayd-internal reports faas_seal_domain_loaded{domain=\"edge\"} 1 and the previous release left the rollback window")
		}
		report, err = migrateDomain(ctx, store, d, *dir, *fleetKey, *hostKey)
	case sealdomain.Source:
		if !*readersVerified {
			// Before every githubd holds the source identity, a missing
			// copy goes to the fleet recipient githubd opens today.
			report, err = sealmigrate.SealGithubWebhookSecrets(ctx, store, []*agekey.Recipient{fleet.Recipient()})
			break
		}
		report, err = migrateDomain(ctx, store, d, *dir, *fleetKey, *hostKey)
	case sealdomain.Outbound:
		if !*readersVerified {
			return errors.New("re-sealed outbound credentials no longer open with the fleet identity; pass --readers-verified once every outboundd verified the outbound domain and the previous release left the rollback window")
		}
		report, err = migrateDomain(ctx, store, d, *dir, *fleetKey, *hostKey)
	case sealdomain.Runtime:
		if !*readersVerified {
			return errors.New("re-sealed runtime secrets no longer open with the fleet identity; pass --readers-verified once every vmmd reports faas_seal_domain_loaded{domain=\"runtime\"} 1 and the previous release left the rollback window")
		}
		report, err = migrateDomain(ctx, store, d, *dir, *fleetKey, *hostKey)
	case sealdomain.Consumer:
		// The consumer domain has no fleet copies; this is the rotation
		// re-seal (ADR-20261206150000 §2).
		if !*readersVerified {
			return errors.New("re-sealed consumer credentials open only with the new consumer identity; pass --readers-verified once every secretd loaded it (faas_seal_domain_loaded{domain=\"consumer\"} 1 after the rotation converge) beside consumer.age.previous")
		}
		report, err = migrateDomain(ctx, store, d, *dir, *fleetKey, *hostKey)
	}
	if err != nil {
		return err
	}
	if *jsonOut || jsonOutput {
		return json.NewEncoder(osStdout).Encode(report)
	}
	PrintOK(osStdout, "Seal domain %s migrated: %d scanned, %d re-sealed, %d current, %d changed concurrently, %d failed\n",
		report.Domain, report.Scanned, report.Resealed, report.Current, report.Changed, report.Failed)
	if report.Skipped > 0 {
		PrintOK(osStdout, "%d left on the fleet key: %s\n", report.Skipped, skippedReason(report.Domain))
	}
	if report.Failed > 0 {
		return fmt.Errorf("%d envelopes opened with no supplied identity", report.Failed)
	}
	return nil
}

type sealDomainCheckOptions struct {
	dsn, dbEnv        string
	domain            sealdomain.Domain
	dir               string
	fleetKey, hostKey string
	// previous counts <domain>.age.previous with the identities readers
	// drop: the contract step of a key rotation, including the move from
	// a classical to a hybrid key (ADR-20261203090749 §2 step 4).
	previous    bool
	metricsFile string
	jsonOut     bool
}

// runSealDomainCheck counts the domain's values that the fleet and host
// identities still open, without writing or applying the schema. The
// seal_domains role runs it before a reader drops those identities (ADR
// 20261022111812, step 4); it fails while any remain. With previous it
// counts the domain's .previous identity too.
func runSealDomainCheck(o sealDomainCheckOptions) (retErr error) {
	d, dir, jsonOut := o.domain, o.dir, o.jsonOut
	// A census that fails before it counts removes the classical metric's
	// file, so a dashboard does not keep showing an older count, 0 included,
	// after the census stopped proving it.
	counted := false
	defer func() {
		if o.previous && !counted {
			retErr = errors.Join(retErr, removeTextfileMetric(o.metricsFile))
		}
	}()
	pool, err := openFleetSealPool(o.dsn, o.dbEnv)
	if err != nil {
		return err
	}
	defer pool.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	store := state.NewPgStore(pool)
	domain, err := loadMigrationDomainIdentity(ctx, store, d, dir)
	if err != nil {
		return err
	}
	// Only the identities the readers drop count: the domain's own
	// .previous stays with them through a rotation unless the check is
	// for dropping it.
	previousPath, previousKind := "", agekey.Kind("")
	if o.previous {
		// A missing .previous would leave nothing to count, and the census
		// would pass without proving anything about the key being dropped.
		previousPath = sealdomain.PreviousIdentityPath(dir, d)
		prev, err := secretbox.LoadHostKey(previousPath)
		if errors.Is(err, secretbox.ErrHostKeyNotFound) {
			return fmt.Errorf("--previous: no %s identity at %s; run the check where readers still stage it, or without --previous once it is gone", d, previousPath)
		}
		if err != nil {
			return fmt.Errorf("load the previous %s identity: %w", d, err)
		}
		previousKind = prev.Kind()
	}
	// The consumer domain has no fleet copies, so its check always counts
	// what consumer.age.previous still opens: secretd drops that identity
	// once none remain.
	legacyNames := "the fleet or host identity"
	var legacy []*agekey.Identity
	switch {
	case d == sealdomain.Consumer:
		legacyNames = "the previous consumer identity"
		legacy, err = sealdomain.LoadReaderIdentities(sealdomain.PreviousIdentityPath(dir, d))
	case o.previous:
		legacyNames = "the previous, fleet or host identity"
		legacy, err = sealdomain.LoadReaderIdentities(previousPath, o.fleetKey, o.hostKey)
	default:
		legacy, err = sealdomain.LoadReaderIdentities("", o.fleetKey, o.hostKey)
	}
	if err != nil && !errors.Is(err, sealdomain.ErrNoIdentity) {
		return err
	}
	var report sealmigrate.MigrationReport
	switch d {
	case sealdomain.Storage:
		report, err = sealmigrate.CheckStorage(ctx, store, domain, legacy)
	case sealdomain.Alerting:
		report, err = sealmigrate.CheckAlerting(ctx, store, domain, legacy)
	case sealdomain.Source:
		report, err = sealmigrate.CheckSource(ctx, store, domain, legacy)
	case sealdomain.Build:
		report, err = sealmigrate.CheckBuild(ctx, store, domain, legacy)
	case sealdomain.Runtime:
		report, err = sealmigrate.CheckRuntime(ctx, store, domain, legacy)
	case sealdomain.Edge:
		report, err = sealmigrate.CheckEdge(ctx, store, domain, legacy)
	case sealdomain.Delivery:
		report, err = sealmigrate.CheckDelivery(ctx, store, domain, legacy)
	case sealdomain.Control:
		report, err = sealmigrate.CheckControl(ctx, store, domain, legacy)
	case sealdomain.Consumer:
		report, err = sealmigrate.CheckConsumer(ctx, store, domain, legacy)
	default:
		report, err = sealmigrate.CheckOutbound(ctx, store, domain, legacy)
	}
	if err != nil {
		return err
	}
	counted = true
	// Fleet and host identities are classical. When the domain's own
	// identity is hybrid and its .previous classical (the move to a hybrid
	// key), every legacy identity is classical, so what they still open is
	// what the move has left to re-seal. In any other rotation the count is
	// not a classical one: the metric's file is removed rather than left
	// holding an older value.
	if o.previous {
		var err error
		if domain.Kind() == agekey.Hybrid && previousKind == agekey.Classic {
			err = writeSealDomainClassicalMetric(o.metricsFile, d, report.Pending)
		} else {
			err = removeTextfileMetric(o.metricsFile)
		}
		if err != nil {
			return err
		}
	}
	if jsonOut {
		if err := json.NewEncoder(osStdout).Encode(report); err != nil {
			return err
		}
	} else {
		PrintOK(osStdout, "Seal domain %s checked: %d scanned, %d still open with %s, %d current, %d failed\n",
			report.Domain, report.Scanned, report.Pending, legacyNames, report.Current, report.Failed)
		if report.Skipped > 0 {
			PrintOK(osStdout, "%d left on the fleet key: %s\n", report.Skipped, skippedReason(d))
		}
	}
	if report.Pending > 0 {
		return fmt.Errorf("%d %s values still open with %s; run seal-domain migrate --domain %s --readers-verified until none remain before its readers drop those identities", report.Pending, d, legacyNames, d)
	}
	if report.Skipped > 0 {
		return fmt.Errorf("%d %s values are left on the fleet key (%s); wait for them before its readers drop the fleet and host identities", report.Skipped, d, skippedReason(d))
	}
	return nil
}

// skippedReason says why a domain's skipped values stay on the fleet key.
func skippedReason(d sealdomain.Domain) string {
	switch d {
	case sealdomain.Account:
		return "project environment clone values cannot be re-sealed in place; they clear as their clones finish"
	case sealdomain.Alerting:
		return "open MCP readiness incidents carry copies of their route's key; they clear as the incidents resolve"
	case sealdomain.Source:
		return "unexpired GitHub install tokens sealed before the domain; they expire within the hour and githubd seals their successors to the domain"
	case sealdomain.Build:
		return "unexpired crash captures imaged encrypts or stages with the fleet key; vmmd seals new ones at the source, and these expire within seven days"
	case sealdomain.Edge:
		return "application-standard log destinations are immutable versions sealed before the domain; publish a new version of each standard's destination (its drains follow)"
	case sealdomain.Runtime:
		return "short-lived copies (an open config guard's replaced secrets, a cutover's unpublished credentials) and crash capture keys sealed before the domain; they clear as guards close, cutovers finish and captures expire"
	}
	return "application-standard log destinations and the drains they manage cannot be re-sealed in place yet"
}

// runRuntimeBindingPass binds every stored runtime secret to its account
// (ADR-20261023173624). Unlike the domain migration it needs no fleet
// identity: once the runtime migration is complete the domain opens every
// envelope, and the legacy identities are used only when present.
func runRuntimeBindingPass(dsn, dbEnv, dir, fleetKey, hostKey, signingKey string, jsonOut bool) error {
	pool, err := openFleetSealPool(dsn, dbEnv)
	if err != nil {
		return err
	}
	defer pool.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	if err := db.MigrateUp(ctx, pool); err != nil {
		return fmt.Errorf("apply schema before the runtime binding pass: %w", err)
	}
	store := state.NewPgStore(pool)
	uninstall, err := installResealSigner(ctx, signingKey, store)
	if err != nil {
		return err
	}
	defer uninstall()
	domain, err := loadMigrationDomainIdentity(ctx, store, sealdomain.Runtime, dir)
	if err != nil {
		return err
	}
	legacy, err := sealdomain.LoadReaderIdentities("", fleetKey, hostKey)
	if err != nil && !errors.Is(err, sealdomain.ErrNoIdentity) {
		return err
	}
	report, err := sealmigrate.BindRuntime(ctx, store, domain, legacy)
	if err != nil {
		return err
	}
	if jsonOut {
		if err := json.NewEncoder(osStdout).Encode(report); err != nil {
			return err
		}
	} else {
		PrintOK(osStdout, "Runtime secrets bound to their accounts: %d scanned, %d re-sealed, %d current, %d changed concurrently, %d bound to another account, %d failed\n",
			report.Scanned, report.Resealed, report.Current, report.Changed, report.Mismatched, report.Failed)
		for _, cursor := range report.MismatchedDocuments {
			_, _ = fmt.Fprintf(osStdout, "  bound to another account: %s\n", cursor)
		}
	}
	if report.Mismatched > 0 {
		return fmt.Errorf("%d documents hold a secret bound to another account; investigate them before requiring bindings", report.Mismatched)
	}
	if report.Failed > 0 {
		return fmt.Errorf("%d documents could not be bound: an envelope opened with no supplied identity, or the document has no owner", report.Failed)
	}
	return nil
}

// loadMigrationDomainIdentity loads a domain's identity and checks that it
// is the one the domain's probe was sealed to.
func loadMigrationDomainIdentity(ctx context.Context, store *state.PgStore, d sealdomain.Domain, dir string) (*agekey.Identity, error) {
	domain, err := secretbox.LoadHostKey(sealdomain.IdentityPath(dir, d))
	if err != nil {
		return nil, fmt.Errorf("load %s domain identity: %w", d, err)
	}
	probe, err := store.LoadSealDomainProbe(ctx, sealdomain.ProbeKey(d, domain.Kind()))
	if err != nil {
		return nil, fmt.Errorf("load %s %s probe (run seal-domain verify --publish first): %w", d, domain.Kind(), err)
	}
	if probe.Recipient != domain.Recipient().String() {
		return nil, fmt.Errorf("the %s probe is sealed to %s, not this identity's %s", d, probe.Recipient, domain.Recipient())
	}
	return domain, nil
}

// migrateDomain re-seals a wired domain's rows to its identity after
// checking that the identity is the one the domain's probe was sealed to.
func migrateDomain(ctx context.Context, store *state.PgStore, d sealdomain.Domain, dir, fleetKey, hostKey string) (sealmigrate.MigrationReport, error) {
	domain, err := loadMigrationDomainIdentity(ctx, store, d, dir)
	if err != nil {
		return sealmigrate.MigrationReport{}, err
	}
	// During a key rotation <domain>.age.previous opens the rows sealed to
	// the old identity; they are re-sealed to the new one like legacy rows.
	legacy, err := sealdomain.LoadReaderIdentities(sealdomain.IdentityPath(dir, d)+".previous", fleetKey, hostKey)
	if err != nil {
		return sealmigrate.MigrationReport{}, err
	}
	switch d {
	case sealdomain.Runtime:
		return sealmigrate.MigrateRuntime(ctx, store, domain, legacy)
	case sealdomain.Source:
		return sealmigrate.MigrateSource(ctx, store, domain, legacy)
	case sealdomain.Build:
		return sealmigrate.MigrateBuild(ctx, store, domain, legacy)
	case sealdomain.Edge:
		// With no legacy or previous identity left there is nothing to
		// re-seal, but the verifier backfill still runs.
		report := sealmigrate.MigrationReport{Domain: sealdomain.Edge, Target: domain.Recipient().String()}
		if len(legacy) > 0 {
			if report, err = sealmigrate.MigrateEdge(ctx, store, domain, legacy); err != nil {
				return report, err
			}
		}
		// ADR-20261110210000 slice 3h: every basic-auth credential,
		// including the ones just re-sealed into new blobs, gets its
		// verify-only form.
		verifiers, err := sealmigrate.BackfillBasicAuthVerifiers(ctx, store, store, append([]*agekey.Identity{domain}, legacy...))
		report.BasicAuthVerifiers = &verifiers
		return report, err
	case sealdomain.Alerting:
		return sealmigrate.MigrateAlerting(ctx, store, domain, legacy)
	case sealdomain.Storage:
		return sealmigrate.MigrateStorage(ctx, store, domain, legacy)
	case sealdomain.Control:
		return sealmigrate.MigrateControl(ctx, store, domain, legacy)
	case sealdomain.Delivery:
		return sealmigrate.MigrateDelivery(ctx, store, domain, legacy)
	case sealdomain.Account:
		return sealmigrate.MigrateAccount(ctx, store, domain, legacy)
	case sealdomain.Consumer:
		return sealmigrate.MigrateConsumer(ctx, store, domain, legacy)
	}
	return sealmigrate.MigrateOutbound(ctx, store, domain, legacy)
}

// writeSealDomainMetric keeps the series one label wide: a node stages one
// identity per domain, and the JSON report names its kind.
func writeSealDomainMetric(path string, d sealdomain.Domain, ready bool) error {
	if path == "" {
		return nil
	}
	value := 0
	if ready {
		value = 1
	}
	return writeTextfileMetric(path,
		"# HELP faas_seal_domain_ready 1 when this node opened the seal domain's probe with its staged identity.\n"+
			"# TYPE faas_seal_domain_ready gauge\n"+
			"faas_seal_domain_ready{domain=\""+string(d)+"\"} "+strconv.Itoa(value)+"\n")
}

// writeSealDomainClassicalMetric records how many of d's values still open
// with a classical identity once d's own identity is hybrid
// (ADR-20261203090749 §2 step 3). It reaches 0 before readers drop the
// classical <domain>.age.previous.
func writeSealDomainClassicalMetric(path string, d sealdomain.Domain, n int) error {
	if path == "" {
		return nil
	}
	return writeTextfileMetric(path,
		"# HELP faas_seal_domain_classical_envelopes Values of the seal domain that a classical identity still opens after the domain moved to a hybrid post-quantum key.\n"+
			"# TYPE faas_seal_domain_classical_envelopes gauge\n"+
			"faas_seal_domain_classical_envelopes{domain=\""+string(d)+"\"} "+strconv.Itoa(n)+"\n")
}

// removeTextfileMetric removes a node_exporter textfile, if there is one.
func removeTextfileMetric(path string) error {
	if path == "" {
		return nil
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// writeTextfileMetric replaces a node_exporter textfile atomically.
func writeTextfileMetric(path, body string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".seal-domain-prom-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := tmp.WriteString(body); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}
