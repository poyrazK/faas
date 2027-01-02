package main

// `gregale sandbox session` (ADR-20261122132055 step 10): create, list, read,
// pause, resume, fork and close sandbox sessions. create --count N is a batch
// create (ADR-20261027090013 item 16). `gregale sandbox` itself is the
// agent runs group, so sessions sit under their own subnoun (owner's call).

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

const (
	sandboxSessionsUsage      = "usage: gregale sandbox session <create|open|checkout|exec|logs|events|service|stack|workspace|doctor|attach|import|export|folder|sync|undo|list|get|usage|stats|update|pause|resume|fork|transfer|compare|network|port-forward|ssh|remote-control|preview-token|rm> [args]"
	sandboxSessionCreateUsage = "usage: gregale sandbox session create [--name NAME [--get-or-create]] [--count N] [--preset P | --template T] [--kind ephemeral|persistent [--paused-retention DURATION]] [--cli-app SLUG] [--identity NAME] [--private-app APP[@ENV]]... [--private-caller APP[@ENV]]... [--connector NAME:SERVICE[,SERVICE]]... [--private-group GROUP --private-name NAME] [--ram-mb N] [--network MODE] [--policy NAME] [--egress-proxy NAME | --static-egress shared] [--browser [--record] [--max-actions N] [--profile NAME [--profile-org ORG] [--profile-mode read_write|read_only]]] [--locale TAG] [--timezone ZONE] [--geolocation LAT,LONG[,ACCURACY]] [--device NAME | --viewport WxH[@SCALE] [--mobile]] [--user-agent UA] [--capture-bodies] [--allow-payment-frames] [--dialogs accept|dismiss|leave] [--request-rules FILE] [--block TYPES] [--briefing=false] [--self-service ACTIONS] [--docker [--registry-credentials PROJECT=REGISTRIES]] [--storage-state FILE] [--credential ENV=GROUP/KEY@HOSTS]... [--credential-value ENV@HOSTS]... [--npm-credential GROUP/KEY[@HOST]]... [--model INTEGRATION_ID=GROUP/KEY]... [--credentials-file FILE] [--type-credential NAME=GROUP/KEY@SITES[:totp]]... [--type-credential-value NAME=ENV@SITES[:totp]]... [--checkpoint NAME] [--volume NAME:/path[:ro]]... [--lifetime DURATION] [--label K=V]..."
	sandboxSessionListUsage   = "usage: gregale sandbox session list [--paused] [--state STATE] [--limit N] | --name NAME"
	sandboxSessionPauseUsage  = "usage: gregale sandbox session pause <id> [--mode full|filesystem] [--no-wait] [--wait-timeout D]"
	sandboxSessionResumeUsage = "usage: gregale sandbox session resume <id> [--accept-older-volume-versions] [--no-wait] [--wait-timeout D]"
	sandboxSessionForkUsage   = "usage: gregale sandbox session fork <id> [--count N] [--name NAME] [--kind ephemeral|persistent]"
	sandboxSessionPollDefault = 2 * time.Second
)

// sandboxSessionPoll is how often pause and resume waits poll; tests shorten it.
var sandboxSessionPoll = sandboxSessionPollDefault

func cmdSandboxSessions(args []string) int {
	parent, _ := lookupCliCommand("sandbox-sessions")
	if len(args) == 0 {
		PrintUsage(os.Stderr, sandboxSessionsUsage, "sandbox-sessions")
		return 1
	}
	args, code := resolveSandboxSessionName(args)
	if code != 0 {
		return code
	}
	switch args[0] {
	case subCreate:
		return cmdSandboxSessionCreate(args[1:])
	case "open":
		return cmdSandboxSessionOpen(args[1:])
	case "checkout":
		return cmdSandboxSessionCheckout(args[1:])
	case "exec":
		return cmdSandboxSessionExec(args[1:])
	case "logs":
		return cmdSandboxSessionLogs(args[1:])
	case "events":
		return cmdSandboxSessionEvents(args[1:])
	case "service":
		return cmdSandboxSessionService(args[1:])
	case "stack":
		return cmdSandboxSessionStack(args[1:])
	case "workspace":
		return cmdSandboxSessionWorkspace(args[1:])
	case "doctor":
		return cmdSandboxSessionDoctor(args[1:])
	case "attach":
		return cmdSandboxSessionAttach(args[1:])
	case "import":
		return cmdSandboxSessionImport(args[1:])
	case "export":
		return cmdSandboxSessionExport(args[1:])
	case "folder":
		return cmdSandboxSessionFolder(args[1:])
	case subList:
		return cmdSandboxSessionList(args[1:])
	case subGet:
		return cmdSandboxSessionGet(args[1:])
	case "usage":
		return cmdSandboxSessionUsage(args[1:])
	case "preview-token":
		return cmdSandboxSessionPreviewToken(args[1:])
	case "stats":
		return cmdSandboxSessionStats(args[1:])
	case "update":
		return cmdSandboxSessionUpdate(args[1:])
	case "pause":
		return cmdSandboxSessionPauseResume(args[1:], true)
	case "resume":
		return cmdSandboxSessionPauseResume(args[1:], false)
	case "fork":
		return cmdSandboxSessionFork(args[1:])
	case "transfer":
		return cmdSandboxSessionTransfer(args[1:])
	case "compare":
		return cmdSandboxSessionCompare(args[1:])
	case "network":
		return cmdSandboxSessionNetwork(args[1:])
	case "network-suggestion":
		return cmdSandboxSessionNetworkSuggest(args[1:])
	case "traffic":
		return cmdSandboxSessionTraffic(args[1:])
	case "expose":
		return cmdSandboxSessionExpose(args[1:])
	case "calls":
		return cmdSandboxSessionCalls(args[1:])
	case "port-forward":
		return cmdSandboxSessionPortForward(args[1:])
	case "ssh":
		return cmdSandboxSessionSSH(args[1:])
	case "remote-control":
		return cmdSandboxSessionRemoteControl(args[1:])
	case "watch":
		return cmdSandboxSessionWatch(args[1:])
	case "sync":
		return cmdSandboxSessionSync(args[1:])
	case "undo":
		return cmdSandboxSessionSyncRestore(args[1:])
	case subRm:
		return cmdSandboxSessionRm(args[1:])
	}
	printCommandValidation(os.Stderr, "unknown sandbox session subcommand %q\n", args[0])
	return unknownSubcommandChoices(os.Stderr, "sandbox-sessions", parent, args[0])
}

// sandboxSessionIDVerbs take a session as their first argument.
var sandboxSessionIDVerbs = []string{"exec", "logs", "events", "doctor", "attach", "import", "export", subGet, "usage", "stats",
	"update", "pause", "resume", "fork", "ssh", "expose", "port-forward", "traffic", "calls", "watch", subRm}

// resolveSandboxSessionName lets those verbs take the name given at create in
// place of the ID (prod hunt r172). Only an argument right after the verb is
// read as a name; one no open session has is passed on unchanged, so the
// command reports it as before.
func resolveSandboxSessionName(args []string) ([]string, int) {
	if len(args) < 2 || !slices.Contains(sandboxSessionIDVerbs, args[0]) || args[1] == "" || strings.HasPrefix(args[1], "-") {
		return args, 0
	}
	if _, err := uuid.Parse(args[1]); err == nil {
		return args, 0
	}
	client, err := authedClient()
	if err != nil {
		return args, 0 // the command itself asks for a login
	}
	out, err := client.ListSandboxesNamed(context.Background(), args[1])
	if err != nil {
		return args, 0
	}
	var ids []string
	for _, session := range out.Items {
		if session.Name == args[1] {
			ids = append(ids, session.ID)
		}
	}
	switch len(ids) {
	case 0:
		return args, 0
	case 1:
		resolved := slices.Clone(args)
		resolved[1] = ids[0]
		return resolved, 0
	}
	return nil, printErr("Several sandbox sessions have this name", fmt.Errorf("%q names %s; pass one ID", args[1], strings.Join(ids, ", ")))
}

// cmdSandboxSessionCreate queues sessions alike: one create, or with
// --count above 1 one batch that is admitted whole or not at all.
func cmdSandboxSessionCreate(args []string) int {
	flags, positional := splitArgsForFlags(args, "browser", "record", "mobile", "capture-bodies", "allow-payment-frames", "get-or-create", "briefing")
	fs := newFlagSet("sandbox session create", flag.ContinueOnError)
	count := fs.Int("count", 1, "sessions to start, within the plan's SandboxBatchCreateMax")
	preset := fs.String("preset", "", "the harness preset (default codex)")
	template := fs.String("template", "", "start from this sandbox template's newest build")
	kind := fs.String("kind", "", "ephemeral (default) or persistent")
	identity := fs.String("identity", "", "let processes in the session mint OIDC tokens for this identity name")
	cliApp := fs.String("cli-app", "", "grant the guest CLI read-only access to this personal app")
	var privateApps multiFlag
	fs.Var(&privateApps, "private-app", "let the session call this internal app at APP.internal, or APP.ENV.internal outside production (repeatable)")
	var privateCallers multiFlag
	fs.Var(&privateCallers, "private-caller", "let this app connect to the session at SESSION_ID.sandbox.internal, on any TCP port (repeatable)")
	var connectors multiFlag
	fs.Var(&connectors, "connector", "let the session reach these services of a connector at SERVICE.NAME.connector.internal: NAME:SERVICE[,SERVICE] (repeatable)")
	privateGroup := fs.String("private-group", "", "join the sessions of this group; each reaches the others at NAME.sandbox.internal")
	privateName := fs.String("private-name", "", "with --private-group: this session's name in the group")
	ramMB := fs.Int("ram-mb", 0, "VM memory in MB, within the plan")
	network := fs.String("network", "", "egress: none, registries (default) or web")
	policy := fs.String("policy", "", "use this network policy (see gregale sandbox network policy); uses web")
	egressProxy := fs.String("egress-proxy", "", "a web session leaves through this egress proxy")
	staticEgress := fs.String("static-egress", "", "leave from a published address you can allowlist: shared")
	browser := fs.Bool("browser", false, "boot the sandbox browser in the session")
	record := fs.Bool("record", false, "record the browser session")
	maxActions := fs.Int("max-actions", 0, "the most browser actions the session runs (default: the plan's)")
	lifetime := fs.Duration("lifetime", 0, "end the session after this long (default: the plan's longest)")
	pausedRetention := fs.String("paused-retention", "", "with --kind persistent: keep the session this long while paused, such as 180d (default: the plan's days)")
	profile := fs.String("profile", "", "start the browser with this saved browser profile")
	profileOrg := fs.String("profile-org", "", "the organization that owns --profile")
	profileMode := fs.String("profile-mode", "", "read_write (default) or read_only")
	locale := fs.String("locale", "", "the browser's or desktop's language, such as de-DE")
	timezone := fs.String("timezone", "", "the browser's or desktop's IANA timezone, such as Europe/Berlin")
	geolocation := fs.String("geolocation", "", "the browser's location: LAT,LONG[,ACCURACY_METRES]")
	device := fs.String("device", "", "the browser renders as this device (see sandbox browser devices list)")
	viewport := fs.String("viewport", "", "the browser's viewport: WIDTHxHEIGHT[@SCALE]")
	mobile := fs.Bool("mobile", false, "with --viewport: a mobile layout with touch")
	userAgent := fs.String("user-agent", "", "the browser's user agent, over the device's; {chrome} is its version")
	captureBodies := fs.Bool("capture-bodies", false, "the browser also keeps response and request bodies in its network capture")
	paymentFrames := fs.Bool("allow-payment-frames", false, "let agents type into payment providers' frames (Stripe, Adyen, PayPal...); without it they only read them")
	dialogs := fs.String("dialogs", "", "how the browser answers pages' JavaScript dialogs: accept, dismiss or leave (default: OK alerts, cancel questions)")
	requestRules := fs.String("request-rules", "", "the browser's request rules from its first page: a JSON file (see sandbox browser rules)")
	blockTypes := fs.String("block", "", "the browser blocks these resource types from its first page, comma-separated (e.g. image,media,font)")
	docker := fs.Bool("docker", false, "start a Docker Engine in the session before it is ready (at least 1024 MB; raised to it when --ram-mb is unset)")
	briefing := fs.Bool("briefing", true, "tell the preset's coding agent about its sandbox (--briefing=false leaves it out)")
	selfService := fs.String("self-service", "", "what the sandbox may do to itself, comma-separated: checkpoint, extend, ports")
	registryCredentials := fs.String("registry-credentials", "", "with --docker: docker pull with the project's stored registry credentials, brokered: PROJECT=REGISTRY[,REGISTRY]")
	storageState := fs.String("storage-state", "", "load these logins (a Playwright storageState file) into the browser once it runs")
	checkpoint := fs.String("checkpoint", "", "start from this checkpoint's memory and disk; it fixes the session's shape")
	var volumeArgs multiFlag
	fs.Var(&volumeArgs, "volume", "attach a named volume NAME:/path[:rw|:ro[@VERSION]] (repeatable)")
	var labelArgs, credentialArgs, credentialValueArgs, typeCredentialArgs, typeCredentialValueArgs multiFlag
	fs.Var(&typeCredentialArgs, "type-credential", "a browser's or desktop's typed credential from a secret group: NAME=GROUP/KEY@SITE[,SITE][:totp] (repeatable)")
	fs.Var(&typeCredentialValueArgs, "type-credential-value", "a browser's or desktop's typed credential from the local variable ENV: NAME=ENV@SITE[,SITE][:totp] (repeatable)")
	fs.Var(&labelArgs, "label", "label K=V (repeatable)")
	fs.Var(&credentialArgs, "credential", "broker a secret group value: ENV=GROUP/KEY@HOST[,HOST] (repeatable)")
	fs.Var(&credentialValueArgs, "credential-value", "broker the local variable ENV's value: ENV@HOST[,HOST] (repeatable)")
	var npmCredentialArgs, modelArgs multiFlag
	fs.Var(&npmCredentialArgs, "npm-credential", "npm installs private packages with this secret group token: GROUP/KEY[@REGISTRY_HOST] (repeatable)")
	fs.Var(&modelArgs, "model", "give the session an AI gateway integration: INTEGRATION_ID=GROUP/KEY, an access token's secret (repeatable)")
	credentialsFile := fs.String("credentials-file", "", "credentials as a JSON array, with request rules and forwards; - is stdin")
	name := fs.String("name", "", "name the session among the account's open ones; with --count, NAME-1, NAME-2 and so on")
	getOrCreate := fs.Bool("get-or-create", false, "with --name: use the open session of that name when there is one")
	idempotencyKey := fs.String("idempotency-key", "", "reuse this key when retrying; a repeat returns the first call's sessions (24 h)")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 0 || *count < 1 || (*preset != "" && *template != "") {
		PrintUsage(os.Stderr, sandboxSessionCreateUsage, "sandbox-sessions")
		return 1
	}
	if *egressProxy != "" && *network == "" {
		*network = api.SandboxNetworkWeb
	}
	if *egressProxy != "" && *network != api.SandboxNetworkWeb {
		printCommandValidation(os.Stderr, "--egress-proxy needs --network web\n")
		return 1
	}
	if *staticEgress != "" && *network == "" {
		*network = api.SandboxNetworkWeb
	}
	if problem := sandboxStaticEgressProblem(*staticEgress, *network, *egressProxy); problem != "" {
		printCommandValidation(os.Stderr, "%s\n", problem)
		return 1
	}
	if problem := sandboxBrowserFlagsProblem(*browser, *preset == "desktop", *record, *maxActions, *profile, *profileOrg, *profileMode, *lifetime); problem != "" {
		printCommandValidation(os.Stderr, "%s\n", problem)
		return 1
	}
	labels, err := sandboxSessionLabels(labelArgs)
	if err != nil {
		printCommandValidation(os.Stderr, "%v\n", err)
		return 1
	}
	var state []byte
	if *storageState != "" {
		if !*browser {
			printCommandValidation(os.Stderr, "--storage-state needs --browser\n")
			return 1
		}
		if state, err = readStorageStateFile(*storageState); err != nil {
			printCommandValidation(os.Stderr, "%v\n", err)
			return 1
		}
	}
	creds, err := sandboxAllCredentialFlags(credentialArgs, credentialValueArgs, typeCredentialArgs, typeCredentialValueArgs, lookupEnv)
	if err != nil {
		printCommandValidation(os.Stderr, "%v\n", err)
		return 1
	}
	extra, err := sandboxExtraCredentials(npmCredentialArgs, modelArgs, *credentialsFile, os.Stdin)
	if err == nil {
		creds, err = allSandboxCredentials(creds, extra)
	}
	if err != nil {
		printCommandValidation(os.Stderr, "%v\n", err)
		return 1
	}
	if problem := sandboxNameProblem(*name, *getOrCreate, *count); problem != "" {
		printCommandValidation(os.Stderr, "%s\n", problem)
		return 1
	}
	if (len(creds) > 0 || *policy != "") && *network == "" {
		*network = api.SandboxNetworkWeb
	}
	geo, err := sandboxGeolocationFlag(*geolocation)
	if err != nil {
		printCommandValidation(os.Stderr, "%v\n", err)
		return 1
	}
	vp, err := sandboxViewportFlag(*viewport, *mobile)
	if err != nil {
		printCommandValidation(os.Stderr, "%v\n", err)
		return 1
	}
	rules, err := sandboxRequestRulesInput(*requestRules, *blockTypes, os.Stdin)
	if err != nil {
		printCommandValidation(os.Stderr, "%v\n", err)
		return 1
	}
	registryCreds, err := sandboxRegistryCredentialsFlag(*registryCredentials)
	if err != nil {
		printCommandValidation(os.Stderr, "%v\n", err)
		return 1
	}
	req := api.CreateSandboxRequest{Name: *name, GetOrCreate: *getOrCreate, Preset: *preset, Template: *template, Kind: *kind, CLIApp: *cliApp, Identity: *identity, RAMMB: *ramMB, Labels: labels,
		Browser: *browser, Record: *record, MaxActions: *maxActions, LifetimeS: int((*lifetime + time.Second - 1) / time.Second),
		Locale: *locale, Timezone: *timezone, Geolocation: geo, Device: *device, Viewport: vp, UserAgent: *userAgent,
		CaptureBodies: *captureBodies, AllowPaymentFrames: *paymentFrames, Dialogs: *dialogs, Credentials: creds, Docker: *docker, RegistryCredentials: registryCreds,
		RequestRules: rules.RequestRules, BlockResourceTypes: rules.BlockResourceTypes, SelfService: splitCommaList(*selfService)}
	if !*briefing {
		req.Briefing = briefing
	}
	if *pausedRetention != "" {
		if req.PausedRetentionS, err = sandboxPausedRetentionFlag(*pausedRetention); err != nil {
			printCommandValidation(os.Stderr, "%v\n", err)
			return 1
		}
	}
	if req.Private, err = sandboxPrivateFlags(privateApps, privateCallers, connectors, *privateGroup, *privateName, *count); err != nil {
		printCommandValidation(os.Stderr, "%v\n", err)
		return 1
	}
	if *profile != "" {
		req.BrowserProfile = &api.SandboxBrowserProfileRef{Name: *profile, Mode: *profileMode, Org: *profileOrg}
	}
	if *network != "" {
		req.Network = &api.SandboxNetwork{Mode: *network, Policy: *policy, EgressProxy: *egressProxy, StaticEgress: *staticEgress}
	}
	if *checkpoint != "" {
		if *count != 1 {
			printCommandValidation(os.Stderr, "start several sessions from a checkpoint with gregale sandbox checkpoint start %s --count %d\n", *checkpoint, *count)
			return 1
		}
		req.Checkpoint = *checkpoint
	}
	if req.Volumes, err = parseSandboxVolumeFlags(volumeArgs); err != nil {
		printCommandValidation(os.Stderr, "%v\n", err)
		return 1
	}
	if req.Preset == "" && req.Template == "" && req.Checkpoint == "" {
		req.Preset = api.AgentPresetCodex
	}
	if *idempotencyKey != "" && !api.ValidSandboxJobKey(*idempotencyKey) {
		printCommandValidation(os.Stderr, "--idempotency-key must be printable ASCII without spaces, at most %d bytes\n", api.OperationIdempotencyKeyMaxBytes)
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	// ADR-20261213183141 §6: the same key on a retry returns the first
	// call's sessions instead of starting more.
	ctx := context.Background()
	if *idempotencyKey != "" {
		ctx = api.ContextWithIdempotencyKey(ctx, *idempotencyKey)
	}
	var created []api.Sandbox
	if *count == 1 {
		sb, err := client.CreateSandbox(ctx, req)
		if err != nil {
			return printErr("Could not create the sandbox session", err)
		}
		created = []api.Sandbox{sb}
	} else {
		out, err := client.CreateSandboxes(ctx, api.CreateSandboxesRequest{CreateSandboxRequest: req, Count: *count})
		if err != nil {
			return printErr("Could not create the sandbox sessions", err)
		}
		created = out.Sandboxes
	}
	// ADR-20261206194509 §5: the logins go in once each session runs. A
	// failed load closes every session created, as the SDKs do, so none is
	// left running unseen.
	for _, s := range created {
		if state == nil {
			break
		}
		out, err := loadSandboxStorageState(context.Background(), client, s.ID, state)
		if err != nil && s.Reused {
			// The session was open before this command: it is not ours to close.
			return printErr(fmt.Sprintf("Could not load the storage state into %s", s.ID), err)
		}
		if err != nil {
			closeSandboxesQuietly(context.Background(), client, created)
			return printErr(fmt.Sprintf("Could not load the storage state into %s; closed the %d session(s) created", s.ID, len(created)), err)
		}
		if !jsonOutput {
			printStorageStateLoaded(s.ID, out)
		}
	}
	for i := range created {
		created[i].Token, created[i].TokenExpiresAt = "", nil
	}
	if jsonOutput {
		return jsonOut(writeNDJSON(created))
	}
	for _, s := range created {
		if s.Reused {
			_, _ = fmt.Fprintf(os.Stderr, "%s is already open; its options are unchanged.\n", s.Name)
		}
		_, _ = fmt.Fprintf(osStdout, "%s  %s  %s\n", s.ID, s.State, s.Kind)
		printSandboxCredentials(s.Credentials)
		printSandboxPrivate(s.Private)
	}
	return 0
}

// sandboxStaticEgressProblem refuses --static-egress where the session has no
// address of its own to leave from; apid checks the plan and the pool.
func sandboxStaticEgressProblem(staticEgress, network, egressProxy string) string {
	switch {
	case staticEgress == "":
		return ""
	case egressProxy != "":
		return "--static-egress and --egress-proxy exclude each other: a proxied session leaves from the proxy's address"
	case network == api.SandboxNetworkNone:
		return "--static-egress needs --network web or registries"
	}
	return ""
}

// sandboxBrowserFlagsProblem refuses --profile without --browser, --record
// without --browser or --preset desktop, and a negative cap; apid checks
// them against the plan.
func sandboxBrowserFlagsProblem(browser, desktop, record bool, maxActions int, profile, profileOrg, profileMode string, lifetime time.Duration) string {
	switch {
	case !browser && profile != "":
		return "--profile needs --browser"
	case !browser && !desktop && record:
		return "--record needs --browser or --preset desktop"
	case maxActions < 0:
		return "--max-actions must be at least 1"
	case lifetime < 0:
		return "--lifetime must be positive"
	case profile == "" && (profileOrg != "" || profileMode != ""):
		return "--profile-org and --profile-mode go with --profile"
	}
	return ""
}

// sandboxGeolocationFlag parses --geolocation LAT,LONG[,ACCURACY]; apid
// checks the ranges (ADR-20261204171327 §1).
func sandboxGeolocationFlag(v string) (*api.SandboxGeolocation, error) {
	if v == "" {
		return nil, nil
	}
	parts := strings.Split(v, ",")
	if len(parts) < 2 || len(parts) > 3 {
		return nil, fmt.Errorf("--geolocation is LAT,LONG or LAT,LONG,ACCURACY_METRES; got %q", v)
	}
	lat, err1 := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
	long, err2 := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
	if err1 != nil || err2 != nil || math.IsNaN(lat) || math.IsInf(lat, 0) || math.IsNaN(long) || math.IsInf(long, 0) {
		return nil, fmt.Errorf("--geolocation latitude and longitude are numbers such as 52.52,13.405; got %q", v)
	}
	geo := &api.SandboxGeolocation{Latitude: lat, Longitude: long}
	if len(parts) == 3 {
		acc, err := strconv.Atoi(strings.TrimSpace(parts[2]))
		if err != nil || acc < 1 {
			return nil, fmt.Errorf("--geolocation accuracy is whole metres of at least 1; got %q", parts[2])
		}
		geo.Accuracy = acc
	}
	return geo, nil
}

// sandboxViewportFlag parses --viewport WxH[@SCALE] and --mobile; apid
// checks the device as a whole (ADR-20261205144118 §1).
func sandboxViewportFlag(v string, mobile bool) (*api.SandboxViewport, error) {
	if v == "" {
		if mobile {
			return nil, errors.New("--mobile goes with --viewport; a --device knows whether it is mobile")
		}
		return nil, nil
	}
	vp, err := api.ParseSandboxViewport(v)
	if err != nil {
		return nil, fmt.Errorf("--viewport: %w", err)
	}
	vp.Mobile = mobile
	return &vp, nil
}

// sandboxSessionLabels parses repeated K=V flags.
func sandboxSessionLabels(args []string) (map[string]string, error) {
	if len(args) == 0 {
		return nil, nil
	}
	out := make(map[string]string, len(args))
	for _, a := range args {
		k, v, ok := strings.Cut(a, "=")
		if !ok || k == "" {
			return nil, fmt.Errorf("--label %q: want K=V", a)
		}
		out[k] = v
	}
	return out, nil
}

func cmdSandboxSessionList(args []string) int {
	flags, positional := splitArgsForFlags(args, "paused")
	fs := newFlagSet("sandbox session list", flag.ContinueOnError)
	paused := fs.Bool("paused", false, "only paused persistent sessions")
	state := fs.String("state", "", "only sessions in this state")
	limit := fs.Int("limit", 0, "sessions per page (default 50)")
	name := fs.String("name", "", "only the open session of this name")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 0 || (*paused && *state != "" && *state != "paused") ||
		(*name != "" && (*paused || *state != "" || *limit != 0)) {
		PrintUsage(os.Stderr, sandboxSessionListUsage, "sandbox-sessions")
		return 1
	}
	if *paused {
		*state = "paused"
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	var out api.SandboxList
	if *name != "" {
		out, err = client.ListSandboxesNamed(context.Background(), *name)
	} else {
		out, err = client.ListSandboxes(context.Background(), *state, "", *limit)
	}
	if err != nil {
		return printErr("Could not list sandbox sessions", err)
	}
	for i := range out.Items {
		out.Items[i].Token, out.Items[i].TokenExpiresAt = "", nil
	}
	if jsonOutput {
		return jsonOut(writeNDJSON(out.Items))
	}
	if len(out.Items) == 0 {
		printEmptyResult("sandbox sessions", *state, "")
		return 0
	}
	_, _ = fmt.Fprintf(osStdout, "%-36s  %-9s  %-10s  %7s  %-20s  %s\n", "ID", "STATE", "KIND", "RAM_MB", "PAUSED", "STORED")
	for _, s := range out.Items {
		_, _ = fmt.Fprintf(osStdout, "%-36s  %-9s  %-10s  %7d  %-20s  %s\n", s.ID, s.State, s.Kind, s.RAMMB, sandboxSessionTime(s.PausedAt), sandboxSessionBytes(s.StoredBytes))
	}
	if out.NextBefore != "" {
		_, _ = fmt.Fprintln(os.Stderr, "More sessions exist; narrow with --state or --paused.")
	}
	return 0
}

func cmdSandboxSessionGet(args []string) int {
	if len(args) != 1 {
		PrintUsage(os.Stderr, "usage: gregale sandbox session get <id>", "sandbox-sessions")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	s, err := client.GetSandbox(context.Background(), args[0])
	if err != nil {
		return printErr("Could not read the sandbox session", err)
	}
	// The view's data-plane token is a credential; the CLI never prints it.
	s.Token, s.TokenExpiresAt = "", nil
	if jsonOutput {
		return jsonOut(writeJSON(s))
	}
	printSandboxSession(s)
	return 0
}

// cmdSandboxSessionUsage prints a session's measured use and its unbilled
// estimate (ADR-20261214155209 §1).
func cmdSandboxSessionUsage(args []string) int {
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		return cmdSandboxSessionUsageReport(args)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	u, err := client.SandboxUsage(context.Background(), args[0])
	if err != nil {
		return printErr("Could not read the sandbox session's usage", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(u))
	}
	printSandboxUsage(u)
	return 0
}

func printSandboxUsage(u api.SandboxUsage) {
	row := func(k, v string) { _, _ = fmt.Fprintf(osStdout, "%-10s %s\n", k+":", v) }
	secs := func(s float64) string { return (time.Duration(s * float64(time.Second))).Round(time.Second).String() }
	row("running", secs(u.RunningSeconds))
	// PausedSeconds counts frozen time too. An ephemeral session never
	// pauses, so the row is not called "paused": its idle time is frozen.
	row("idle", fmt.Sprintf("%s, not billed (%s frozen, %s paused)", secs(u.PausedSeconds), secs(u.FrozenSeconds),
		secs(max(u.PausedSeconds-u.FrozenSeconds, 0))))
	row("memory", fmt.Sprintf("%.4f GB-hours, peak %d MB", u.GBHours, u.PeakMemoryMB))
	row("charge", sandboxChargeText(u))
	switch {
	case u.UpdatedAt == nil:
		row("measured", "not yet (vmmd reports every minute)")
	case u.Final:
		row("measured", "final, "+u.UpdatedAt.UTC().Format(time.RFC3339))
	default:
		row("measured", "as of "+u.UpdatedAt.UTC().Format(time.RFC3339))
	}
}

// sandboxChargeText describes the session's charge (ADR-20261214155209
// amendment 1); an older apid sends only the estimate.
func sandboxChargeText(u api.SandboxUsage) string {
	c := u.Charge
	if c.Basis == "" {
		e := u.Estimate //nolint:staticcheck // an apid older than the charge sends only the estimate
		return fmt.Sprintf("%s at %s/GB-hour, not billed", formatOverageUSD(e.AmountMillicents), formatOverageUSD(e.RateMillicentsPerGBHour))
	}
	var text string
	if c.Basis == api.SandboxUsageChargeIncluded {
		text = "$0, within your plan's included GB-hours"
	} else {
		text = fmt.Sprintf("%s past your plan's included GB-hours, at %s/GB-hour", formatOverageUSD(c.AmountMillicents),
			formatOverageUSD(c.RateMillicentsPerGBHour))
	}
	if !c.Billed {
		text += " (not billed yet)"
	}
	return text
}

func printSandboxSession(s api.Sandbox) {
	row := func(k, v string) {
		if v != "" {
			_, _ = fmt.Fprintf(osStdout, "%-12s %s\n", k+":", v)
		}
	}
	row("id", s.ID)
	row("state", s.State)
	row("kind", s.Kind)
	row("source", firstNonEmpty(s.Template, s.Image, s.Preset))
	row("ram_mb", fmt.Sprint(s.RAMMB))
	if s.VCPU > 0 {
		row("vcpu", fmt.Sprint(s.VCPU))
	}
	if s.VolumeGB > 0 {
		row("volume_gb", fmt.Sprint(s.VolumeGB))
	}
	row("created", s.CreatedAt.UTC().Format(time.RFC3339))
	row("expires", s.ExpiresAt.UTC().Format(time.RFC3339))
	row("network", sandboxSessionNetwork(s.Network))
	if s.Browser {
		row("browser", "on")
	}
	row("device", sandboxSessionDevice(s))
	row("locale", s.Locale)
	row("timezone", s.Timezone)
	row("labels", sandboxSessionLabelText(s.Labels))
	if s.Record {
		row("record", "on")
	}
	if s.AllowPaymentFrames {
		row("payment_frames", "agents may type")
	}
	if s.MaxActions > 0 {
		row("max_actions", fmt.Sprint(s.MaxActions))
	}
	if s.PausedAt != nil {
		row("paused", sandboxSessionTime(s.PausedAt))
		row("durability", s.Durability)
		row("deleted_after", s.ExpiresAt.UTC().Format(time.RFC3339))
	}
	if s.PausedRetentionS > 0 {
		row("paused_retention", sandboxRetentionText(s.PausedRetentionS))
	}
	if s.StoredBytes > 0 {
		row("stored", sandboxSessionBytes(s.StoredBytes))
	}
	if s.ResumedCold {
		row("resumed", "cold (memory from before the last pause was lost)")
	}
	row("forked_from", s.ForkedFrom)
	row("identity", s.Identity)
	if s.Outcome != nil {
		row("outcome", strings.TrimSpace(s.Outcome.Code+" "+s.Outcome.Message))
	}
	if s.EndedInError != nil {
		row("ended_in_error", strconv.FormatBool(*s.EndedInError))
	}
}

// sandboxSessionNetwork is the session's network mode with its egress
// proxy or static egress, if it has one.
func sandboxSessionNetwork(n api.SandboxNetwork) string {
	if n.Policy != "" {
		policy := n.Policy
		n.Policy = ""
		return sandboxSessionNetwork(n) + " with policy " + policy
	}
	if n.EgressProxy != "" {
		return n.Mode + " via proxy " + n.EgressProxy
	}
	if n.StaticEgress != "" {
		return n.Mode + " from a " + n.StaticEgress + " static address"
	}
	return n.Mode
}

// sandboxSessionDevice is a browser session's device and viewport.
func sandboxSessionDevice(s api.Sandbox) string {
	var parts []string
	if s.Device != "" {
		parts = append(parts, s.Device)
	}
	if v := s.Viewport; v != nil && v.Width > 0 {
		vp := fmt.Sprintf("%dx%d", v.Width, v.Height)
		if v.Scale > 0 && v.Scale != 1 {
			vp += fmt.Sprintf(" @%gx", v.Scale)
		}
		parts = append(parts, vp)
	}
	return strings.Join(parts, " ")
}

// sandboxSessionLabelText prints labels as sorted key=value pairs.
func sandboxSessionLabelText(labels map[string]string) string {
	pairs := make([]string, 0, len(labels))
	for k, v := range labels {
		pairs = append(pairs, k+"="+v)
	}
	slices.Sort(pairs)
	return strings.Join(pairs, " ")
}

func cmdSandboxSessionPauseResume(args []string, pause bool) int {
	usage, verb, want := sandboxSessionResumeUsage, "resume", "ready"
	if pause {
		usage, verb, want = sandboxSessionPauseUsage, "pause", "paused"
	}
	flags, positional := splitArgsForFlags(args, "no-wait", "accept-older-volume-versions")
	fs := newFlagSet("sandbox session "+verb, flag.ContinueOnError)
	noWait := fs.Bool("no-wait", false, "ask and return without waiting")
	acceptOlder, mode := false, ""
	if pause {
		fs.StringVar(&mode, "mode", "", "full (the default) keeps memory and files; filesystem keeps the files alone, so processes start again on resume")
	} else {
		fs.BoolVar(&acceptOlder, "accept-older-volume-versions", false,
			"resume from the newest reachable version of a named volume whose newer copy was lost with its node")
	}
	waitTimeout := fs.Duration("wait-timeout", 5*time.Minute, "maximum time to wait")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 1 {
		PrintUsage(os.Stderr, usage, "sandbox-sessions")
		return 1
	}
	id := positional[0]
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	call := func(ctx context.Context, id string) (api.Sandbox, error) {
		return client.ResumeSandboxWith(ctx, id, api.ResumeSandboxRequest{AcceptOlderVolumeVersions: acceptOlder})
	}
	if pause {
		call = func(ctx context.Context, id string) (api.Sandbox, error) {
			return client.PauseSandboxWith(ctx, id, api.PauseSandboxRequest{Mode: mode})
		}
	}
	s, err := call(ctx, id)
	if err != nil {
		return printErr("Could not "+verb+" the sandbox session", err)
	}
	if !*noWait {
		if s, err = waitSandboxSession(ctx, client, id, want, *waitTimeout); err != nil {
			return printErr("Could not "+verb+" the sandbox session", err)
		}
	}
	s.Token, s.TokenExpiresAt = "", nil
	if jsonOutput {
		return jsonOut(writeJSON(s))
	}
	PrintOK(osStdout, "Sandbox session %s is %s", id, s.State)
	return 0
}

// waitSandboxSession polls until the session reaches want. A session that
// ends on the way is an error, as is one still on its way at timeout.
func waitSandboxSession(ctx context.Context, client *api.Client, id, want string, timeout time.Duration) (api.Sandbox, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for {
		s, err := client.GetSandbox(ctx, id)
		if err != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return s, fmt.Errorf("still not %s after %s; check it with `gregale sandbox session get %s`", want, timeout, id)
			}
			return s, err
		}
		switch s.State {
		case want:
			return s, nil
		case "closed", "expired", "failed":
			outcome := ""
			if s.Outcome != nil {
				outcome = ": " + strings.TrimSpace(s.Outcome.Code+" "+s.Outcome.Message)
			}
			return s, fmt.Errorf("the session %s%s", s.State, outcome)
		case "paused":
			// agentd refused the resume: the session is back to paused with
			// no request pending and says why in its outcome.
			if want == "ready" && s.ResumeRequestedAt == nil && s.Outcome != nil {
				return s, fmt.Errorf("the resume was refused: %s", strings.TrimSpace(s.Outcome.Code+" "+s.Outcome.Message))
			}
		}
		select {
		case <-ctx.Done():
			return s, fmt.Errorf("still %s after %s; check it with `gregale sandbox session get %s`", s.State, timeout, id)
		case <-time.After(sandboxSessionPoll):
		}
	}
}

func cmdSandboxSessionFork(args []string) int {
	flags, positional := splitArgsForFlags(args)
	fs := newFlagSet("sandbox session fork", flag.ContinueOnError)
	count := fs.Int("count", 1, "sessions to start, within the plan's SandboxForkMax")
	name := fs.String("name", "", "name the fork among the account's open sessions; with --count, NAME-1, NAME-2 and so on")
	kind := fs.String("kind", "", "the forks' kind: ephemeral (default) or persistent")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 1 || *count < 1 {
		PrintUsage(os.Stderr, sandboxSessionForkUsage, "sandbox-sessions")
		return 1
	}
	if problem := sandboxNamesProblem(*name, *count); problem != "" {
		printCommandValidation(os.Stderr, "%s\n", problem)
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	markSandboxFork(context.Background(), client, positional[0])
	out, err := client.ForkSandbox(context.Background(), positional[0], api.ForkSandboxRequest{Name: *name, Count: *count, Kind: *kind})
	if err != nil {
		return printErr("Could not fork the sandbox session", err)
	}
	for i := range out.Forks {
		out.Forks[i].Token, out.Forks[i].TokenExpiresAt = "", nil
	}
	if jsonOutput {
		return jsonOut(writeNDJSON(out.Forks))
	}
	printStartedSandboxes(out.Forks)
	return 0
}

func cmdSandboxSessionRm(args []string) int {
	if len(args) != 1 {
		PrintUsage(os.Stderr, "usage: gregale sandbox session delete <id>", "sandbox-sessions")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if _, err := client.CloseSandbox(context.Background(), args[0]); err != nil {
		return printErr("Could not close the sandbox session", err)
	}
	if !jsonOutput {
		PrintOK(osStdout, "Closed sandbox session %s", args[0])
	}
	return 0
}

func sandboxSessionTime(t *time.Time) string {
	if t == nil {
		return "-"
	}
	return t.UTC().Format(time.RFC3339)
}

func sandboxSessionBytes(n int64) string {
	switch {
	case n <= 0:
		return "-"
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30))
	default:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	}
}
