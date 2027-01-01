package main

// High-level resource attachment commands. These commands intentionally
// compose the provider-neutral resource APIs instead of introducing another
// provisioning path. The experience mirrors App Platform's useful default:
// bind a managed resource to an app and let the platform inject the runtime
// configuration.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/postgressetup"
)

const (
	addResourceDefaultWait = 5 * time.Minute
	addResourcePollEvery   = 2 * time.Second
)

var (
	addBucketNameRE   = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)
	addBucketPrefixRE = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,47}$`)
)

type addPostgresResult struct {
	AppID           string                      `json:"app_id"`
	Database        api.ManagedPostgresDatabase `json:"database"`
	Binding         api.ManagedPostgresBinding  `json:"binding"`
	DatabaseCreated bool                        `json:"database_created"`
}

type addBucketResult struct {
	AppID          string                 `json:"app_id"`
	Bucket         api.ObjectBucket       `json:"bucket"`
	Binding        addBucketBindingResult `json:"binding"`
	BucketCreated  bool                   `json:"bucket_created"`
	BindingCreated bool                   `json:"binding_created"`
}

type addBucketBindingResult struct {
	ID         string                                    `json:"id"`
	BucketID   string                                    `json:"bucket_id"`
	Scope      string                                    `json:"scope"`
	Prefix     string                                    `json:"prefix"`
	Permission string                                    `json:"permission"`
	SecretKeys api.ObjectStorageComputeBindingSecretKeys `json:"secret_keys"`
	// Keyless bindings carry no stored key (ADR-20261208152756).
	Keyless        bool `json:"keyless,omitempty"`
	AWSSDKDefaults bool `json:"aws_sdk_defaults,omitempty"`
}

func cmdAdd(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, "usage: gregale add <postgres|bucket|redis|datadog|ai|function>", "add")
		return 1
	}
	if args[0] == "search" && searchCLI() {
		return cmdAddSearch(args[1:])
	}
	switch args[0] {
	case "postgres":
		return cmdAddPostgres(args[1:])
	case "bucket":
		return cmdAddBucket(args[1:])
	case "redis":
		return cmdAddRedis(args[1:])
	case "datadog":
		return cmdAddDatadog(args[1:])
	case "ai":
		return cmdAddAI(args[1:])
	case "function":
		return cmdAddFunction(args[1:])
	default:
		printCommandValidation(os.Stderr, "unknown add resource %q\n", args[0])
		return unknownSubcommandChoices(os.Stderr, "add", nestedCliCommand("add"), args[0])
	}
}

// cmdAddBucket creates (or reuses) an object bucket for an app and binds its
// provider-neutral S3 settings into the app's sealed environment. The API
// returns only secret names for compute bindings; this command deliberately
// projects out even the non-secret access-key identifier from its result.
func cmdAddBucket(args []string) int {
	// Flags may follow NAME, as the help shows; Go's flag parsing stopped at
	// NAME and dropped them (Hunt 14 H14-13).
	fs := newFlagSet("add bucket", flag.ContinueOnError)
	appSlug := fs.String("app", "", "app slug (defaults to the linked app)")
	scope := fs.String("env", "", "environment scope (defaults to linked project environment)")
	fs.Var(newStringAlias(scope), "scope", "environment scope (alias for --env)")
	region := fs.String("region", "", "object-storage region (uses the account default when omitted)")
	public := fs.Bool("public", false, "serve objects publicly from the app host")
	serveAt := fs.String("serve-at", "", "public mount path (required with --public)")
	objectLock := fs.Bool("object-lock", false, "create the bucket with Object Lock; permanent, keeps every object version, and cannot be added later on some storage")
	versioning := fs.Bool("versioning", false, "create the bucket versioned; permanent, keeps every object version, and cannot be added later on some storage")
	permission := fs.String("permission", api.ObjectBucketPermissionReadWrite, "compute binding permission: read|write|read_write")
	label := fs.String("label", "compute", "label for the bucket-scoped compute credential")
	prefix := fs.String("prefix", "", "uppercase prefix for injected storage secret names")
	keyPrefix := fs.String("key-prefix", "", "limit the binding to object keys under this prefix, e.g. segments/L0/ (preview)")
	keyless := fs.Bool("keyless", false, "bind without a stored key: the app gets 30-minute credentials from its workload identity (preview)")
	waitTimeout := fs.Duration("wait-timeout", addResourceDefaultWait, "maximum time to wait for the bucket to become ready")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	// In the app's checkout --app defaults to the linked app, like the
	// other app-scoped commands; add printed usage there (prod hunt r51).
	fillLinkedApp(appSlug)
	resolvedScope, resolveErr := resolveEnvironmentFlagOrContext(*scope)
	if resolveErr != nil {
		return printErr("Could not read local project context", resolveErr)
	}
	*scope = resolvedScope
	usage := "usage: gregale add bucket NAME [--app APP] [--env SCOPE] [--region REGION] [--public --serve-at PATH] [--object-lock] [--permission read|write|read_write] [--label LABEL] [--prefix PREFIX] [--key-prefix KEYS/] [--keyless] [--wait-timeout DURATION]"
	// A standalone app reads the default scope, so --env defaults to it once
	// the app is known; only a project app outside a linked checkout needs
	// --env (Snapbox SB-2). The CLI named the answer and still made the user
	// pass it (Hunt 32 H32-23).
	if name := strings.TrimSpace(fs.Arg(0)); fs.NArg() == 1 && !addBucketNameRE.MatchString(name) {
		return printErr("Invalid bucket name", fmt.Errorf("%q must start with a lowercase letter and use only lowercase letters, digits and hyphens, at most 63 characters", name))
	}
	if fs.NArg() != 1 || strings.TrimSpace(*appSlug) == "" || !api.ValidAppSlug(strings.TrimSpace(*appSlug)) ||
		(strings.TrimSpace(*scope) != "" && api.ValidateScope(strings.TrimSpace(*scope)) != nil) ||
		!addBucketNameRE.MatchString(strings.TrimSpace(fs.Arg(0))) || !objectStoragePermissionOK(*permission) ||
		(strings.TrimSpace(*label) == "" || len(strings.TrimSpace(*label)) > 64) ||
		(strings.TrimSpace(*prefix) != "" && !addBucketPrefixRE.MatchString(strings.TrimSpace(*prefix))) ||
		!objectstorage.ValidPublicReadPath(*public, strings.TrimSpace(*serveAt)) || *waitTimeout < 0 {
		PrintUsage(os.Stderr, usage, "add")
		return 1
	}

	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	app, err := client.GetApp(ctx, strings.TrimSpace(*appSlug))
	if err != nil {
		return printErr("Could not find app", err)
	}
	if strings.TrimSpace(*scope) == "" {
		if app.ProjectID != "" {
			PrintFail(os.Stderr, "--env is required outside a linked project: a project app's bucket credentials go to one of its environments' scopes")
			return 1
		}
		*scope = "default"
	}
	appName := strings.TrimSpace(app.Slug)
	if appName == "" {
		appName = strings.TrimSpace(*appSlug)
	}
	name := strings.TrimSpace(fs.Arg(0))
	catalog, err := client.ListObjectBuckets(ctx, appName)
	if err != nil {
		return printErr("Could not list object-storage buckets", err)
	}
	bucket, found, err := findAddObjectBucket(catalog.Items, name, strings.TrimSpace(*scope))
	if err != nil {
		return printErr("Could not resolve object-storage bucket", err)
	}
	bucketCreated := false
	// Object Lock and versioning are chosen at creation; resending the
	// create for an existing bucket lets the server confirm it has them
	// (ADR-20261119065000, ADR-20261220081023).
	if !found || *objectLock || *versioning {
		// add bucket always binds; on a plan without compute bindings the bind
		// step is refused, so refuse before leaving an unattached bucket.
		if problem := addBucketBindingUnavailable(ctx, client); problem != nil {
			return printErr("Cannot attach a bucket to this app", problem)
		}
		createCtx := api.ContextWithIdempotencyKey(ctx, addResourceIdempotencyKey("bucket", appName, name, *scope))
		bucket, err = client.CreateObjectBucket(createCtx, appName, api.CreateObjectBucketRequest{
			Name: name, Scope: strings.TrimSpace(*scope), Region: strings.TrimSpace(*region), Public: *public, ServeAt: strings.TrimSpace(*serveAt), ObjectLock: *objectLock, Versioning: *versioning,
		})
		if err != nil {
			return printErr("Could not create object-storage bucket", err)
		}
		bucketCreated = !found
	}
	bucket, err = waitForObjectBucket(ctx, client, appName, bucket, *waitTimeout)
	if err != nil {
		return printErr("Object-storage bucket is not ready", err)
	}

	bindingPrefix := strings.TrimSpace(*prefix)
	if bindingPrefix == "" {
		bindingPrefix = defaultAddBucketBindingPrefix(bucket.Name)
	}
	bindings, err := client.ListObjectStorageComputeBindings(ctx, appName, bucket.ID)
	if err != nil {
		return printErr("Could not list object-storage bindings", err)
	}
	binding, bindingFound := findAddBucketBinding(bindings.Items, bucket.Scope, bindingPrefix)
	if bindingFound && binding.KeyPrefix != *keyPrefix {
		return printErr("Could not attach object-storage bucket", fmt.Errorf("binding %s already exists with key prefix %q; use another --prefix, or delete it first", bindingPrefix, binding.KeyPrefix))
	}
	if bindingFound && *keyless && !binding.Keyless {
		return printErr("Could not attach object-storage bucket", fmt.Errorf("binding %s already exists with a stored key; switch it with `gregale app binding object-storage convert %s %s %s`", bindingPrefix, appName, bucket.Name, binding.ID))
	}
	if bindingFound && !*keyless && binding.Keyless {
		return printErr("Could not attach object-storage bucket", fmt.Errorf("binding %s already exists without a stored key; pass --keyless, or delete it first to bind with a key", bindingPrefix))
	}
	bindingCreated := false
	if !bindingFound {
		keyParts := bucketBindingKeyParts(appName, bucket.ID, bucket.Scope, bindingPrefix, *keyPrefix)
		if *keyless {
			keyParts = append(keyParts, "keyless")
		}
		bindingCtx := api.ContextWithIdempotencyKey(ctx, addResourceIdempotencyKey("binding", keyParts...))
		binding, err = client.CreateObjectStorageComputeBinding(bindingCtx, appName, bucket.ID, api.CreateObjectStorageComputeBindingRequest{
			Label: strings.TrimSpace(*label), Permission: *permission, Prefix: bindingPrefix, KeyPrefix: *keyPrefix, Keyless: *keyless,
		})
		if err != nil {
			return printErr("Could not attach object-storage bucket", err)
		}
		bindingCreated = true
	}

	result := addBucketResult{
		AppID: app.ID, Bucket: bucket, Binding: projectAddBucketBinding(binding, *permission),
		BucketCreated: bucketCreated, BindingCreated: bindingCreated,
	}
	if jsonOutput {
		return jsonOut(writeJSON(result))
	}
	if bucketCreated {
		_, _ = fmt.Fprintf(osStdout, "Provisioned object-storage bucket %s (id %s).\n", bucket.Name, bucket.ID)
	} else {
		_, _ = fmt.Fprintf(osStdout, "Using object-storage bucket %s (id %s).\n", bucket.Name, bucket.ID)
	}
	_, _ = fmt.Fprintf(osStdout, "Attached %s to app %s in %s as %s (%s).\n", bucket.Name, appName, bucket.Scope, bindingPrefix, *permission)
	if binding.Keyless {
		printKeylessBindingNote(bindingPrefix, binding.AWSSDKDefaults)
	} else if bindingCreated && !discoveryCapabilityViewContext(ctx).hides(api.ObjectStorageKeylessCapability) {
		// Only an account that can bind keyless hears about it (ADR-20261208152756 amendment 2).
		_, _ = fmt.Fprintf(osStdout, "Tip: --keyless binds without a stored key; switch this one with `gregale app binding object-storage convert %s %s %s`.\n", appName, bucket.Name, binding.ID)
	}
	if bindingCreated {
		// Like a secret change, a new binding is boot environment: running
		// instances keep the one they started with (hunt #9).
		_, _ = fmt.Fprintf(osStdout, "Running instances keep their current environment; the %s_* settings apply when the app next starts. Run `gregale app restart %s` to apply them now.\n", bindingPrefix, appName)
	}
	return 0
}

func findAddObjectBucket(items []api.ObjectBucket, name, scope string) (api.ObjectBucket, bool, error) {
	var match api.ObjectBucket
	for _, candidate := range items {
		if candidate.State == "deleted" || candidate.Name != name || candidate.Scope != scope {
			continue
		}
		if match.ID != "" && candidate.ID != match.ID {
			return api.ObjectBucket{}, false, fmt.Errorf("bucket %q in scope %q is ambiguous; use a fresh name", name, scope)
		}
		match = candidate
	}
	return match, match.ID != "", nil
}

func findAddBucketBinding(items []api.ObjectStorageComputeBinding, scope, prefix string) (api.ObjectStorageComputeBinding, bool) {
	for _, binding := range items {
		if binding.Scope == scope && binding.Prefix == prefix {
			return binding, true
		}
	}
	return api.ObjectStorageComputeBinding{}, false
}

func projectAddBucketBinding(binding api.ObjectStorageComputeBinding, permission string) addBucketBindingResult {
	if strings.TrimSpace(binding.Credential.Permission) != "" {
		permission = binding.Credential.Permission
	}
	return addBucketBindingResult{
		ID: binding.ID, BucketID: binding.BucketID, Scope: binding.Scope, Prefix: binding.Prefix,
		Permission: permission, SecretKeys: binding.SecretKeys, Keyless: binding.Keyless, AWSSDKDefaults: binding.AWSSDKDefaults,
	}
}

// printKeylessBindingNote says how a keyless binding's app gets credentials.
func printKeylessBindingNote(prefix string, awsDefaults bool) {
	if awsDefaults {
		_, _ = fmt.Fprintf(osStdout, "Keyless: no stored key. AWS SDKs pick up 30-minute credentials, the endpoint and the region by themselves (AWS_CONTAINER_CREDENTIALS_FULL_URI, AWS_ENDPOINT_URL_S3, AWS_REGION); use path-style addressing.\n")
		return
	}
	_, _ = fmt.Fprintf(osStdout, "Keyless: no stored key. The app already configures AWS, so point an S3 client's container credentials at %s_CREDENTIALS_URI and its endpoint at %s_ENDPOINT.\n", prefix, prefix)
}

func objectStoragePermissionOK(permission string) bool {
	return permission == api.ObjectBucketPermissionRead || permission == api.ObjectBucketPermissionWrite || permission == api.ObjectBucketPermissionReadWrite
}

func defaultAddBucketBindingPrefix(bucketName string) string {
	var b strings.Builder
	b.WriteString("GREGALE_S3_")
	for _, r := range strings.ToUpper(bucketName) {
		if r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	prefix := strings.TrimRight(b.String(), "_")
	if len(prefix) > 48 {
		prefix = strings.TrimRight(prefix[:48], "_")
	}
	return prefix
}

func waitForObjectBucket(ctx context.Context, client interface {
	ListObjectBuckets(context.Context, string) (api.ObjectBucketList, error)
}, appSlug string, bucket api.ObjectBucket, timeout time.Duration) (api.ObjectBucket, error) {
	if bucket.State == "ready" {
		return bucket, nil
	}
	if bucket.State == "failed" || bucket.State == "deleted" {
		return bucket, fmt.Errorf("bucket is %s", bucket.State)
	}
	if timeout <= 0 {
		return bucket, fmt.Errorf("bucket is %s; retry after provisioning completes", bucket.State)
	}
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	ticker := time.NewTicker(addResourcePollEvery)
	defer ticker.Stop()
	for {
		select {
		case <-waitCtx.Done():
			return bucket, fmt.Errorf("bucket is %s; readiness timeout after %s", bucket.State, timeout)
		case <-ticker.C:
			catalog, err := client.ListObjectBuckets(waitCtx, appSlug)
			if err != nil {
				return bucket, err
			}
			current, found, err := findAddObjectBucket(catalog.Items, bucket.Name, bucket.Scope)
			if err != nil {
				return bucket, err
			}
			if !found {
				return bucket, fmt.Errorf("bucket %q disappeared while provisioning", bucket.Name)
			}
			if current.State == "ready" {
				return current, nil
			}
			if current.State == "failed" || current.State == "deleted" {
				return current, fmt.Errorf("bucket is %s", current.State)
			}
			bucket = current
		}
	}
}

// cmdAddPostgres provisions (or reuses) a managed PostgreSQL database and
// binds it to an app in one operation. NAME is optional; when omitted the
// account-scoped name is derived from the app slug. --database can instead
// select an existing database by ID or name.
func cmdAddPostgres(args []string) int {
	// Flags may follow NAME (Hunt 14 H14-13).
	fs := newFlagSet("add postgres", flag.ContinueOnError)
	appSlug := fs.String("app", "", "app slug (defaults to the linked app)")
	scope := fs.String("env", "", "environment scope (defaults to linked project environment)")
	fs.Var(newStringAlias(scope), "scope", "environment scope (alias for --env)")
	environmentKey := fs.String("environment-key", "DATABASE_URL", "connection environment variable name")
	databaseRef := fs.String("database", "", "existing database ID or name")
	region := fs.String("region", "", "region for a new database (default: the platform default)")
	major := fs.Int("postgres-major", api.ManagedPostgresDefaultMajor, "PostgreSQL major version")
	serviceClass := fs.String("class", "development", "service class: development|burstable|production")
	availability := fs.String("availability", "single_zone", "availability: single_zone|high_availability")
	scaleToZero := fs.Bool("scale-to-zero", true, "suspend compute when idle")
	storage := fs.Int64("storage-bytes", 0, "storage limit in bytes (0 uses plan allowance)")
	restoreWindow := fs.Int64("restore-window-seconds", 0, "point-in-time restore window (0 uses plan allowance)")
	access := fs.String("access", "read_write", "credential access: read_write|read_only|migration|data_api|session")
	withMigrations := fs.Bool("with-migrations", false, "also bind MIGRATION_DATABASE_URL for the release task")
	dryRun := fs.Bool("dry-run", false, "preview database and binding changes without applying them")
	waitTimeout := fs.Duration("wait-timeout", addResourceDefaultWait, "maximum time to wait for the database and binding to become ready")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	// In the app's checkout --app defaults to the linked app, like the
	// other app-scoped commands; add printed usage there (prod hunt r51).
	fillLinkedApp(appSlug)
	resolvedScope, resolveErr := resolveEnvironmentFlagOrContext(*scope)
	if resolveErr != nil {
		return printErr("Could not read local project context", resolveErr)
	}
	*scope = resolvedScope
	usage := "usage: gregale add postgres [NAME] [--app APP] [--env SCOPE] [--database REF] [--region REGION] [--class development|burstable|production] [--availability single_zone|high_availability] [--scale-to-zero[=BOOL]] [--environment-key KEY] [--access read_write|read_only|migration|data_api|session] [--with-migrations] [--dry-run] [--wait-timeout DURATION]"
	if fs.NArg() != 0 && fs.NArg() != 1 {
		PrintUsage(os.Stderr, usage, "add")
		return 1
	}
	if invalidPostgresChoice("add postgres", "class", *serviceClass, "availability", *availability, "access", *access) {
		return 1
	}
	// A standalone app defaults --env to the default scope once the app is
	// known, as add bucket does (Hunt 33 H33-55).
	if fs.NArg() > 1 || strings.TrimSpace(*appSlug) == "" || !api.ValidAppSlug(strings.TrimSpace(*appSlug)) ||
		(strings.TrimSpace(*scope) != "" && api.ValidateScope(strings.TrimSpace(*scope)) != nil) ||
		api.ValidateEnvKey(strings.TrimSpace(*environmentKey)) != nil || !postgresAccessOK(*access) ||
		!postgresServiceClassOK(*serviceClass) || !postgresAvailabilityOK(*availability) ||
		*major < 12 || *storage < 0 || *restoreWindow < 0 || *waitTimeout < 0 ||
		(strings.TrimSpace(*databaseRef) != "" && fs.NArg() == 1) {
		PrintUsage(os.Stderr, usage, "add")
		return 1
	}

	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	app, err := client.GetApp(ctx, strings.TrimSpace(*appSlug))
	if err != nil {
		return printErr("Could not find app", err)
	}
	if strings.TrimSpace(*scope) == "" {
		if app.ProjectID != "" {
			PrintFail(os.Stderr, "--env is required outside a linked project: a project app's database binding goes to one of its environments' scopes")
			return 1
		}
		*scope = "default"
	}
	appName := strings.TrimSpace(app.Slug)
	if appName == "" {
		appName = strings.TrimSpace(*appSlug)
	}

	name := ""
	if fs.NArg() == 1 {
		name = strings.TrimSpace(fs.Arg(0))
	} else if strings.TrimSpace(*databaseRef) == "" {
		name = defaultManagedPostgresName(appName)
	}
	reference := strings.TrimSpace(*databaseRef)
	if reference == "" {
		reference = name
	}
	create := api.CreateManagedPostgresDatabaseRequest{
		Name: name, Region: strings.TrimSpace(*region), PostgresMajor: *major,
		ServiceClass: *serviceClass, Availability: *availability, ScaleToZero: scaleToZero,
		StorageLimitBytes: *storage, RestoreWindowSeconds: *restoreWindow,
	}
	if *withMigrations || *dryRun {
		app.Slug = appName
		return runAddPostgresSetup(ctx, client, app, addPostgresSetupOptions{
			Options: postgressetup.Options{
				Scope: strings.TrimSpace(*scope), RuntimeKey: strings.TrimSpace(*environmentKey),
				Access: *access, Reference: reference, ExistingOnly: strings.TrimSpace(*databaseRef) != "",
				Create: create, WithMigrations: *withMigrations,
			},
			dryRun: *dryRun, wait: *waitTimeout,
		})
	}

	catalog, err := client.ListManagedPostgresDatabases(ctx)
	if err != nil {
		return printErr("Could not list managed PostgreSQL databases", err)
	}
	database, found, err := postgressetup.FindDatabase(catalog.Items, reference)
	if err != nil {
		return printErr("Could not resolve managed PostgreSQL database", err)
	}
	databaseCreated := false
	if !found {
		if strings.TrimSpace(*databaseRef) != "" {
			return printErr("Could not find managed PostgreSQL database", fmt.Errorf("no managed database named or identified %q", reference))
		}
		create.Region = defaultPostgresRegion(ctx, client, create.Region)
		if err := addPostgresUnsupported(ctx, client, create.Region, *access, *availability, *serviceClass, true); err != nil {
			return printErr("Cannot create managed PostgreSQL database", err)
		}
		database, err = createAddPostgresDatabase(ctx, client, appName, *scope, *environmentKey, create)
		if err != nil {
			return printErr("Could not create managed PostgreSQL database", err)
		}
		databaseCreated = true
	}

	database, err = waitForManagedPostgresDatabase(ctx, client, database, *waitTimeout)
	if err != nil {
		return printErr("Managed PostgreSQL database is not ready", err)
	}
	if !databaseCreated {
		if err := addPostgresUnsupported(ctx, client, database.Region, *access, *availability, database.ServiceClass, false); err != nil {
			return printErr("Cannot attach managed PostgreSQL database", err)
		}
	}
	bindingIsNew := postgresBindingIsNew(ctx, client, database.ID, app.ID, strings.TrimSpace(*scope), strings.TrimSpace(*environmentKey))
	bindingCtx := api.ContextWithIdempotencyKey(ctx, addResourceIdempotencyKey("binding", app.ID, database.ID, *scope, *environmentKey))
	binding, err := client.CreateManagedPostgresBinding(bindingCtx, database.ID, api.CreateManagedPostgresBindingRequest{
		AppID: app.ID, Scope: strings.TrimSpace(*scope), EnvironmentKey: strings.TrimSpace(*environmentKey), Access: *access,
	})
	if err != nil {
		adopted, ok := adoptPostgresBindingAfterUncertainError(ctx, client, err, database.ID, app.ID, strings.TrimSpace(*scope), strings.TrimSpace(*environmentKey))
		if !ok {
			return printErr("Could not attach managed PostgreSQL database", err)
		}
		binding = adopted
	}
	binding, err = waitForManagedPostgresBinding(ctx, client, binding, *waitTimeout)
	if err != nil {
		return printErr("Managed PostgreSQL binding is not ready", err)
	}
	announcePostgresEgress(app)

	result := addPostgresResult{AppID: app.ID, Database: database, Binding: binding, DatabaseCreated: databaseCreated}
	if jsonOutput {
		return jsonOut(writeJSON(result))
	}
	if databaseCreated {
		_, _ = fmt.Fprintf(osStdout, "Provisioned managed PostgreSQL database %s.\n", database.Name)
	} else {
		_, _ = fmt.Fprintf(osStdout, "Using managed PostgreSQL database %s.\n", database.Name)
	}
	_, _ = fmt.Fprintf(osStdout, "Attached %s to app %s as %s (%s).\n", database.Name, appName, binding.EnvironmentKey, binding.Scope)
	if bindingIsNew {
		printPostgresBindingDelivery(osStdout, appName, binding.EnvironmentKey, binding.Access)
		printAddPostgresMigrationHint(osStdout, database.Name, appName, app.Type, binding.Scope, binding.Access)
	}
	return 0
}

func createAddPostgresDatabase(ctx context.Context, client interface {
	managedPostgresCatalogClient
	CreateManagedPostgresDatabase(context.Context, api.CreateManagedPostgresDatabaseRequest) (api.ManagedPostgresDatabase, error)
}, app, scope, key string, request api.CreateManagedPostgresDatabaseRequest) (api.ManagedPostgresDatabase, error) {
	// All create fields join the key so correcting a rejected request starts a new operation.
	createCtx := api.ContextWithIdempotencyKey(ctx, addResourceIdempotencyKey("database", app, request.Name, scope, key,
		"region", request.Region, "major", fmt.Sprint(request.PostgresMajor), "class", request.ServiceClass, "availability", request.Availability,
		"scale-to-zero", fmt.Sprint(*request.ScaleToZero), "storage", fmt.Sprint(request.StorageLimitBytes), "restore-window", fmt.Sprint(request.RestoreWindowSeconds)))
	database, err := client.CreateManagedPostgresDatabase(createCtx, request)
	if err == nil {
		return database, nil
	}
	adopted, ok := adoptPostgresAfterUncertainError(ctx, client, err, func(items []api.ManagedPostgresDatabase) (api.ManagedPostgresDatabase, bool) {
		found, ok, findErr := postgressetup.FindDatabase(items, request.Name)
		return found, ok && findErr == nil
	})
	if ok {
		return adopted, nil
	}
	return database, err
}

// adoptPostgresAfterUncertainError recovers a create whose response was
// lost. On production-us the first `add postgres` failed after 28 s with
// "provider temporarily unavailable" while the database and its binding had
// committed; the identical rerun succeeded at once (hunt #9, H9-P109). Only a
// server-side or transport failure is uncertain; the request carried an
// idempotency key and database names are unique per account, so a match in a
// fresh catalog read is this request's database.
func adoptPostgresAfterUncertainError(ctx context.Context, client managedPostgresCatalogClient, err error, match func([]api.ManagedPostgresDatabase) (api.ManagedPostgresDatabase, bool)) (api.ManagedPostgresDatabase, bool) {
	var apiErr *APIError
	if errors.As(err, &apiErr) && apiErr.Problem.Status < 500 {
		return api.ManagedPostgresDatabase{}, false
	}
	catalog, listErr := client.ListManagedPostgresDatabases(ctx)
	if listErr != nil {
		return api.ManagedPostgresDatabase{}, false
	}
	return match(catalog.Items)
}

// adoptPostgresBindingAfterUncertainError is the binding counterpart: the
// binding for one app, scope and key is unique, so after a server-side or
// transport failure a live match is this request's binding.
func adoptPostgresBindingAfterUncertainError(ctx context.Context, client interface {
	ListManagedPostgresBindings(context.Context, string) (api.ManagedPostgresBindingList, error)
}, err error, databaseID, appID, scope, key string) (api.ManagedPostgresBinding, bool) {
	var apiErr *APIError
	if errors.As(err, &apiErr) && apiErr.Problem.Status < 500 {
		return api.ManagedPostgresBinding{}, false
	}
	list, listErr := client.ListManagedPostgresBindings(ctx, databaseID)
	if listErr != nil {
		return api.ManagedPostgresBinding{}, false
	}
	for _, binding := range list.Items {
		if binding.AppID == appID && binding.Scope == scope && binding.EnvironmentKey == key && binding.State != "deleted" {
			return binding, true
		}
	}
	return api.ManagedPostgresBinding{}, false
}

func defaultManagedPostgresName(appSlug string) string {
	name := strings.Trim(strings.ToLower(appSlug), "-") + "-postgres"
	if len(name) > 63 {
		name = name[:63]
	}
	return strings.Trim(name, "-")
}

func waitForManagedPostgresDatabase(ctx context.Context, client interface {
	GetManagedPostgresDatabase(context.Context, string) (api.ManagedPostgresDatabase, error)
}, database api.ManagedPostgresDatabase, timeout time.Duration) (api.ManagedPostgresDatabase, error) {
	if database.State == "ready" {
		return database, nil
	}
	if database.State == "failed" || database.State == "deleted" {
		return database, fmt.Errorf("database is %s%s", database.State, postgresLastError(database.LastErrorCode))
	}
	if timeout <= 0 {
		return database, fmt.Errorf("database is %s; retry after provisioning completes", database.State)
	}
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	ticker := time.NewTicker(addResourcePollEvery)
	defer ticker.Stop()
	for {
		select {
		case <-waitCtx.Done():
			return database, fmt.Errorf("database is %s; readiness timeout after %s", database.State, timeout)
		case <-ticker.C:
			current, err := client.GetManagedPostgresDatabase(waitCtx, database.ID)
			if err != nil {
				return database, err
			}
			if current.State == "ready" {
				return current, nil
			}
			if current.State == "failed" || current.State == "deleted" {
				return current, fmt.Errorf("database is %s%s", current.State, postgresLastError(current.LastErrorCode))
			}
			database = current
		}
	}
}

func waitForManagedPostgresBinding(ctx context.Context, client interface {
	GetManagedPostgresBinding(context.Context, string) (api.ManagedPostgresBinding, error)
}, binding api.ManagedPostgresBinding, timeout time.Duration) (api.ManagedPostgresBinding, error) {
	if binding.State == "ready" {
		return binding, nil
	}
	if binding.State == "failed" || binding.State == "deleted" {
		return binding, fmt.Errorf("binding is %s%s", binding.State, postgresLastError(binding.LastErrorCode))
	}
	if timeout <= 0 {
		return binding, fmt.Errorf("binding is %s; retry after credential delivery completes", binding.State)
	}
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	ticker := time.NewTicker(addResourcePollEvery)
	defer ticker.Stop()
	for {
		select {
		case <-waitCtx.Done():
			return binding, fmt.Errorf("binding is %s; readiness timeout after %s", binding.State, timeout)
		case <-ticker.C:
			current, err := client.GetManagedPostgresBinding(waitCtx, binding.ID)
			if err != nil {
				return binding, err
			}
			if current.State == "ready" {
				return current, nil
			}
			if current.State == "failed" || current.State == "deleted" {
				return current, fmt.Errorf("binding is %s%s", current.State, postgresLastError(current.LastErrorCode))
			}
			binding = current
		}
	}
}

func postgresLastError(code string) string {
	if strings.TrimSpace(code) == "" {
		return ""
	}
	return ": " + strings.TrimSpace(code)
}

func addResourceIdempotencyKey(kind string, parts ...string) string {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "gregale:add:%s:%s", kind, strings.Join(parts, "\x00"))
	return "gregale-add-" + kind + "-" + hex.EncodeToString(h.Sum(nil))
}

// bucketBindingKeyParts names a bucket binding for its idempotency key. A key
// prefix joins the key only when set, so retries of an unscoped binding keep
// the key they always had, and a binding re-created with another prefix
// (ADR-20261106114500) never replays the earlier response.
func bucketBindingKeyParts(app, bucketID, scope, envPrefix, keyPrefix string) []string {
	parts := []string{app, bucketID, scope, envPrefix}
	if keyPrefix != "" {
		parts = append(parts, "key-prefix", keyPrefix)
	}
	return parts
}
