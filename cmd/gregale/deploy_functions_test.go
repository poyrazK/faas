package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
)

// fakeFunctionSetClient records the reconcile calls the fan-out makes.
type fakeFunctionSetClient struct {
	apps           map[string]api.AppResponse
	listApps       []api.AppResponse
	crons          map[string][]api.CronResponse
	buckets        map[string][]api.ObjectBucket
	notifications  map[string][]api.ObjectNotificationRule // key: owner/bucket
	endpoints      map[string][]api.InboundWebhookEndpointResponse
	puts           []string
	created        []api.CreateInboundWebhookEndpointRequest
	updatedPaths   []string
	updatedSecrets []string
	idleUpdates    map[string]int
	nextID         int
	// ADR-1342 settings and routes.
	updates  map[string][]api.UpdateAppRequest
	env      map[string]map[string]string
	secrets  map[string]map[string]string
	domains  []api.CustomDomainResponse
	rules    map[string][]api.EdgeRuleResponse
	ruleLog  []string
	eventLog []string
	// ADR-1342 queue bindings and event triggers.
	bindings map[string][]api.QueueBindingResponse
	batches  []api.CreateTriggerBatchRequest
	batchErr string
	volumes  map[string][]api.AppVolumeAttach
}

func (f *fakeFunctionSetClient) AppVolumes(_ context.Context, slug string) (api.AppVolumeList, error) {
	var out api.AppVolumeList
	for _, v := range f.volumes[slug] {
		out.Volumes = append(out.Volumes, api.AppVolume{Name: v.Volume, MountPath: v.MountPath, Version: v.Version})
	}
	return out, nil
}

func (f *fakeFunctionSetClient) PutAppVolumes(_ context.Context, slug string, req api.PutAppVolumesRequest) (api.AppVolumeList, error) {
	if f.volumes == nil {
		f.volumes = map[string][]api.AppVolumeAttach{}
	}
	f.volumes[slug] = req.Volumes
	return api.AppVolumeList{}, nil
}

func newFakeFunctionSetClient() *fakeFunctionSetClient {
	return &fakeFunctionSetClient{
		apps:          map[string]api.AppResponse{},
		crons:         map[string][]api.CronResponse{},
		buckets:       map[string][]api.ObjectBucket{},
		notifications: map[string][]api.ObjectNotificationRule{},
		endpoints:     map[string][]api.InboundWebhookEndpointResponse{},
		idleUpdates:   map[string]int{},
		updates:       map[string][]api.UpdateAppRequest{},
		env:           map[string]map[string]string{},
		secrets:       map[string]map[string]string{},
		rules:         map[string][]api.EdgeRuleResponse{},
		bindings:      map[string][]api.QueueBindingResponse{},
	}
}

func (f *fakeFunctionSetClient) ListQueueBindings(_ context.Context, slug string) ([]api.QueueBindingResponse, error) {
	return f.bindings[slug], nil
}
func (f *fakeFunctionSetClient) CreateQueueBinding(_ context.Context, slug string, req api.CreateQueueBindingRequest) (api.QueueBindingResponse, error) {
	row := api.QueueBindingResponse{ID: f.id(), Name: req.Name, QueueName: req.QueueName, Mode: req.Mode, WorkloadClass: req.WorkloadClass, MaxConcurrency: req.MaxConcurrency, Enabled: *req.Enabled}
	f.bindings[slug] = append(f.bindings[slug], row)
	f.eventLog = append(f.eventLog, "bind:"+slug+":"+req.Name)
	return row, nil
}
func (f *fakeFunctionSetClient) UpdateQueueBinding(_ context.Context, slug, id string, req api.UpdateQueueBindingRequest) (api.QueueBindingResponse, error) {
	for i, row := range f.bindings[slug] {
		if row.ID == id {
			row.QueueName, row.MaxConcurrency = *req.QueueName, *req.MaxConcurrency
			f.bindings[slug][i] = row
			f.eventLog = append(f.eventLog, "rebind:"+slug+":"+row.Name)
			return row, nil
		}
	}
	return api.QueueBindingResponse{}, errors.New("no binding")
}
func (f *fakeFunctionSetClient) DeleteQueueBinding(_ context.Context, slug, id string) error {
	f.bindings[slug] = slices.DeleteFunc(f.bindings[slug], func(row api.QueueBindingResponse) bool { return row.ID == id })
	f.eventLog = append(f.eventLog, "unbind:"+slug)
	return nil
}
func (f *fakeFunctionSetClient) PostTriggersBatchCreate(_ context.Context, req api.CreateTriggerBatchRequest) (map[string]any, error) {
	f.batches = append(f.batches, req)
	if f.batchErr != "" {
		return map[string]any{"created": []any{}, "errors": []any{map[string]any{"message": f.batchErr}}}, nil
	}
	return map[string]any{"created": []any{}}, nil
}

func (f *fakeFunctionSetClient) id() string {
	f.nextID++
	return "id-" + string(rune('a'+f.nextID))
}

func (f *fakeFunctionSetClient) Whoami(context.Context) (api.AccountResponse, error) {
	return api.AccountResponse{ID: "11111111-1111-4111-8111-111111111111", Plan: string(api.PlanPro)}, nil
}
func (f *fakeFunctionSetClient) ListCrons(_ context.Context, slug string) ([]api.CronResponse, error) {
	return f.crons[slug], nil
}
func (f *fakeFunctionSetClient) CreateCron(_ context.Context, slug string, req api.CreateCronRequest) (api.CronResponse, error) {
	cron := api.CronResponse{ID: f.id(), AppID: slug, Schedule: req.Schedule, Path: req.Path}
	f.crons[slug] = append(f.crons[slug], cron)
	return cron, nil
}
func (f *fakeFunctionSetClient) UpdateCron(_ context.Context, id string, _ api.UpdateCronRequest) (api.CronResponse, error) {
	return api.CronResponse{ID: id}, nil
}
func (f *fakeFunctionSetClient) DeleteCron(_ context.Context, id string) error {
	for slug, crons := range f.crons {
		for i, cron := range crons {
			if cron.ID == id {
				f.crons[slug] = append(crons[:i:i], crons[i+1:]...)
				return nil
			}
		}
	}
	return errors.New("no cron")
}
func (f *fakeFunctionSetClient) GetApp(_ context.Context, slug string) (api.AppResponse, error) {
	app, ok := f.apps[slug]
	if !ok {
		return app, &api.APIError{Problem: api.Problem{Status: 404, Detail: "no app " + slug}}
	}
	return app, nil
}
func (f *fakeFunctionSetClient) UpdateApp(_ context.Context, slug string, req api.UpdateAppRequest) (api.AppResponse, error) {
	if req.IdleTimeoutS != nil {
		f.idleUpdates[slug] = *req.IdleTimeoutS
	}
	f.updates[slug] = append(f.updates[slug], req)
	f.eventLog = append(f.eventLog, "update:"+slug)
	return f.apps[slug], nil
}
func (f *fakeFunctionSetClient) PutAppsSlugEnvKey(_ context.Context, slug, key, value string) error {
	if f.env[slug] == nil {
		f.env[slug] = map[string]string{}
	}
	f.env[slug][key] = value
	f.eventLog = append(f.eventLog, "env:"+slug+":"+key)
	return nil
}
func (f *fakeFunctionSetClient) GetAppsSlugEnv(_ context.Context, slug string) (api.AppEnvListResponse, error) {
	var out api.AppEnvListResponse
	for _, key := range slices.Sorted(maps.Keys(f.env[slug])) {
		out.Env = append(out.Env, api.AppEnvResponse{Key: key})
	}
	return out, nil
}
func (f *fakeFunctionSetClient) DeleteAppsSlugEnvKey(_ context.Context, slug, key string) error {
	delete(f.env[slug], key)
	f.eventLog = append(f.eventLog, "unset:"+slug+":"+key)
	return nil
}
func (f *fakeFunctionSetClient) ListSecrets(_ context.Context, slug string) (api.AppSecretListResponse, error) {
	var out api.AppSecretListResponse
	for key := range f.secrets[slug] {
		out.Secrets = append(out.Secrets, api.AppSecretResponse{Key: key})
	}
	return out, nil
}
func (f *fakeFunctionSetClient) SetSecret(_ context.Context, slug, key, value string) error {
	if f.secrets[slug] == nil {
		f.secrets[slug] = map[string]string{}
	}
	f.secrets[slug][key] = value
	f.eventLog = append(f.eventLog, "secret:"+slug+":"+key)
	return nil
}
func (f *fakeFunctionSetClient) ListDomains(context.Context) ([]api.CustomDomainResponse, error) {
	return f.domains, nil
}
func (f *fakeFunctionSetClient) ListEdgeRulesForApp(_ context.Context, slug string) ([]api.EdgeRuleResponse, error) {
	return f.rules[slug], nil
}
func (f *fakeFunctionSetClient) CreateEdgeRule(_ context.Context, slug string, req api.CreateEdgeRuleRequest) (api.EdgeRuleResponse, error) {
	rule := api.EdgeRuleResponse{ID: f.id(), MatchHost: req.MatchHost, MatchPath: req.MatchPath, Kind: req.Kind, Action: req.Action, Name: req.Name, Priority: *req.Priority, Enabled: true}
	f.rules[slug] = append(f.rules[slug], rule)
	f.ruleLog = append(f.ruleLog, "create:"+slug+":"+req.MatchHost+req.MatchPath)
	return rule, nil
}
func (f *fakeFunctionSetClient) DeleteEdgeRule(_ context.Context, id string) error {
	for slug, rules := range f.rules {
		for i, rule := range rules {
			if rule.ID == id {
				f.rules[slug] = append(rules[:i:i], rules[i+1:]...)
				f.ruleLog = append(f.ruleLog, "delete:"+slug+":"+rule.Name)
				return nil
			}
		}
	}
	return errors.New("no rule " + id)
}
func (f *fakeFunctionSetClient) ListApps(context.Context) ([]api.AppResponse, error) {
	return f.listApps, nil
}
func (f *fakeFunctionSetClient) ListObjectBuckets(_ context.Context, slug string) (api.ObjectBucketList, error) {
	return api.ObjectBucketList{Items: f.buckets[slug]}, nil
}
func (f *fakeFunctionSetClient) GetObjectBucketNotifications(_ context.Context, slug, bucket string) (api.ObjectBucketNotifications, error) {
	return api.ObjectBucketNotifications{BucketID: bucket, Rules: f.notifications[slug+"/"+bucket]}, nil
}
func (f *fakeFunctionSetClient) PutObjectBucketNotifications(_ context.Context, slug, bucket string, in api.ObjectBucketNotificationsRequest) (api.ObjectBucketNotifications, error) {
	f.puts = append(f.puts, slug+"/"+bucket)
	f.notifications[slug+"/"+bucket] = in.Rules
	return api.ObjectBucketNotifications{BucketID: bucket, Rules: in.Rules}, nil
}
func (f *fakeFunctionSetClient) ListInboundWebhookEndpoints(_ context.Context, slug string) ([]api.InboundWebhookEndpointResponse, error) {
	return f.endpoints[slug], nil
}
func (f *fakeFunctionSetClient) CreateInboundWebhookEndpoint(_ context.Context, slug string, req api.CreateInboundWebhookEndpointRequest) (api.InboundWebhookEndpointResponse, error) {
	f.created = append(f.created, req)
	endpoint := api.InboundWebhookEndpointResponse{ID: f.id(), Name: req.Name, Provider: req.Provider, DeliveryPath: req.DeliveryPath, EndpointURL: "https://api.gregale.dev/v1/hooks/gwh_" + req.Name}
	f.endpoints[slug] = append(f.endpoints[slug], endpoint)
	return endpoint, nil
}
func (f *fakeFunctionSetClient) UpdateInboundWebhookEndpoint(_ context.Context, slug, id string, req api.UpdateInboundWebhookEndpointRequest) (api.InboundWebhookEndpointResponse, error) {
	if req.DeliveryPath != nil {
		f.updatedPaths = append(f.updatedPaths, slug+":"+id+":"+*req.DeliveryPath)
	}
	if req.SigningSecret != nil {
		f.updatedSecrets = append(f.updatedSecrets, slug+":"+id+":"+*req.SigningSecret)
	}
	return api.InboundWebhookEndpointResponse{ID: id}, nil
}

const testFunctionAppID = "22222222-2222-4222-8222-222222222222"

func argValue(args []string, flag string) string {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == flag {
			return args[i+1]
		}
	}
	return ""
}

func writeFunctionProject(t *testing.T, manifest string, roots ...string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "gregale.yaml"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, root := range roots {
		if err := os.MkdirAll(filepath.Join(dir, root), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, root, "handler.js"), []byte("export default async function handler() { return {} }\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestStripDeployFlags(t *testing.T) {
	got := stripDeployFlags([]string{"--path", "proj", "--yes", "-name=shop", "--env", "A=1", "--runtime", "node24", "--handler=h"}, "path", "name", "runtime", "handler")
	if want := []string{"--yes", "--env", "A=1"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("stripDeployFlags = %v, want %v", got, want)
	}
}

func TestFunctionDeployArgs(t *testing.T) {
	got := functionDeployArgs([]string{"--path", "shop", "--yes"}, plannedFunction{root: "shop/functions/thumbs", slug: "shop-thumbs", runtime: "node24", handler: "handler.handler"})
	want := []string{"--yes", "--path", "shop/functions/thumbs", "--name", "shop-thumbs", "--function", "--runtime", "node24", "--handler", "handler.handler", "--no-triggers"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("functionDeployArgs = %v, want %v", got, want)
	}
}

func TestFunctionSetPlan(t *testing.T) {
	dir := writeFunctionProject(t, "functions:\n  - name: thumbs\n    root: functions/thumbs\n  - name: digest\n    root: functions/digest\n    runtime: python313\n", "functions/thumbs", "functions/digest")
	m, ok, err := functionSetManifest(dir)
	if err != nil || !ok {
		t.Fatalf("functionSetManifest ok=%v err=%v", ok, err)
	}
	planned, err := functionSetDeploy{cwd: filepath.Dir(dir), projectDir: dir, projectSlug: "shop", manifest: m}.plan()
	if err != nil {
		t.Fatal(err)
	}
	if len(planned) != 2 || planned[0].slug != "shop-thumbs" || planned[1].slug != "shop-digest" {
		t.Fatalf("planned = %+v", planned)
	}
	if planned[0].runtime == "" || planned[1].runtime != "python313" {
		t.Fatalf("runtimes = %q, %q", planned[0].runtime, planned[1].runtime)
	}
	if want := filepath.Join(filepath.Base(dir), "functions", "thumbs"); planned[0].root != want {
		t.Fatalf("root = %q, want %q", planned[0].root, want)
	}
}

// ADR-985: functions sharing the project tree each upload the project root
// with their own handler file and inferred runtime.
func TestFunctionSetPlanSharedTree(t *testing.T) {
	dir := writeFunctionProject(t, "functions:\n  - name: resize\n    handler: api/resize.js\n  - name: digest\n    handler: api/digest.py\n  - name: sharp\n    runtime: node24\n    handler: ./api/sharp.mjs\n")
	for name, body := range map[string]string{"api/resize.js": "export async function handler() {}\n", "api/digest.py": "def handler(event, ctx):\n    return {}\n", "api/sharp.mjs": "export default async function handler() {}\n"} {
		if err := os.MkdirAll(filepath.Join(dir, filepath.Dir(name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	m, _, err := functionSetManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	planned, err := functionSetDeploy{cwd: dir, projectDir: dir, projectSlug: "shop", manifest: m}.plan()
	if err != nil {
		t.Fatal(err)
	}
	want := []plannedFunction{
		{slug: "shop-resize", root: ".", runtime: runtimeNode22, handler: "api/resize.js"},
		{slug: "shop-digest", root: ".", runtime: runtimePython312, handler: "api/digest.py"},
		{slug: "shop-sharp", root: ".", runtime: "node24", handler: "api/sharp.mjs"},
	}
	for i, w := range want {
		got := planned[i]
		if got.slug != w.slug || got.root != w.root || got.runtime != w.runtime || got.handler != w.handler {
			t.Errorf("planned[%d] = %+v, want %+v", i, got, w)
		}
	}

	missing := writeFunctionProject(t, "functions:\n  - name: resize\n    handler: api/missing.js\n")
	m, _, _ = functionSetManifest(missing)
	if _, err := (functionSetDeploy{cwd: missing, projectDir: missing, projectSlug: "shop", manifest: m}).plan(); err == nil || !strings.Contains(err.Error(), "is not a file") {
		t.Fatalf("missing handler error = %v", err)
	}
}

// A child deploy of a shared tree names its handler file; the tree has
// several handlers and no handler.* at its root.
func TestResolveDeployShapeExplicitHandlerFile(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"api/a.js", "api/b.js"} {
		if err := os.MkdirAll(filepath.Join(dir, "api"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte("export async function handler() {}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	sh, rt, hnd, err := resolveDeployShape(dir, true, false, true, "node22", "api/a.js")
	if err != nil || sh != shapeFunction || rt != "node22" || hnd != "api/a.js" {
		t.Fatalf("resolveDeployShape = (%d, %q, %q, %v)", sh, rt, hnd, err)
	}
	if _, _, _, err := resolveDeployShape(dir, true, false, true, "node22", "api/missing.js"); err == nil {
		t.Fatal("a missing handler file must still fail")
	}
}

func TestFunctionSetPlanRejections(t *testing.T) {
	missing := writeFunctionProject(t, "functions:\n  - name: thumbs\n    root: functions/thumbs\n")
	m, _, _ := functionSetManifest(missing)
	if _, err := (functionSetDeploy{cwd: missing, projectDir: missing, projectSlug: "shop", manifest: m}).plan(); err == nil || !strings.Contains(err.Error(), "not a directory") {
		t.Fatalf("missing root error = %v", err)
	}
	long := writeFunctionProject(t, "functions:\n  - name: a-very-long-function-name\n    root: f\n    runtime: node24\n", "f")
	m, _, _ = functionSetManifest(long)
	if _, err := (functionSetDeploy{cwd: long, projectDir: long, projectSlug: "a-long-project-slug", manifest: m}).plan(); err == nil || !strings.Contains(err.Error(), "3-40") {
		t.Fatalf("long slug error = %v", err)
	}
}

func TestFunctionSetRunDeploysInOrderAndStopsAtFailure(t *testing.T) {
	dir := writeFunctionProject(t, "functions:\n  - name: a\n    root: fa\n    runtime: node24\n  - name: b\n    root: fb\n    runtime: node24\n  - name: c\n    root: fc\n    runtime: node24\n", "fa", "fb", "fc")
	m, _, _ := functionSetManifest(dir)
	var calls []string
	var out bytes.Buffer
	client := newFakeFunctionSetClient()
	for _, slug := range []string{"shop-a", "shop-b", "shop-c"} {
		client.apps[slug] = api.AppResponse{ID: testFunctionAppID, Slug: slug, Type: "function"}
	}
	d := functionSetDeploy{
		args: []string{"--yes"}, cwd: dir, projectDir: dir, projectSlug: "shop", manifest: m, out: &out,
		deployOne: func(args []string) int {
			name := argValue(args, "--name")
			calls = append(calls, name)
			if name == "shop-b" {
				return 1
			}
			return 0
		},
	}
	if code := d.run(context.Background(), client); code != 1 {
		t.Fatalf("exit = %d, want 1", code)
	}
	if want := []string{"shop-a", "shop-b"}; !reflect.DeepEqual(calls, want) {
		t.Fatalf("deploys = %v, want %v", calls, want)
	}
	for _, line := range []string{"Deployed 1 function(s): shop-a", "Failed: shop-b", "Not attempted: shop-c"} {
		if !strings.Contains(out.String(), line) {
			t.Errorf("summary missing %q:\n%s", line, out.String())
		}
	}
}

func TestFunctionSetRunReconcilesAfterEachDeploy(t *testing.T) {
	manifest := `functions:
  - name: thumbs
    root: f
    runtime: node24
    idle_timeout_s: 45
triggers:
  - kind: cron
    app: thumbs
    schedule: "0 * * * *"
    path: /
`
	dir := writeFunctionProject(t, manifest, "f")
	m, _, _ := functionSetManifest(dir)
	client := newFakeFunctionSetClient()
	client.apps["shop-thumbs"] = api.AppResponse{ID: testFunctionAppID, Slug: "shop-thumbs", Type: "function"}
	client.listApps = []api.AppResponse{{Slug: "shop-thumbs", Type: "function"}, {Slug: "shop-old", Type: "function"}, {Slug: "shop-web", Type: "app"}}
	var out bytes.Buffer
	d := functionSetDeploy{cwd: dir, projectDir: dir, projectSlug: "shop", manifest: m, out: &out, deployOne: func([]string) int { return 0 }}
	if code := d.run(context.Background(), client); code != 0 {
		t.Fatalf("exit = %d\n%s", code, out.String())
	}
	if client.idleUpdates["shop-thumbs"] != 45 {
		t.Fatalf("idle updates = %v", client.idleUpdates)
	}
	if crons := client.crons["shop-thumbs"]; len(crons) != 1 || crons[0].Schedule != "0 * * * *" {
		t.Fatalf("crons = %+v", crons)
	}
	if !strings.Contains(out.String(), "Not in gregale.yaml (kept): shop-old") || strings.Contains(out.String(), "shop-web") {
		t.Fatalf("unlisted report:\n%s", out.String())
	}

	// A planning run deploys nothing remote beyond the child previews.
	client2 := newFakeFunctionSetClient()
	plan := functionSetDeploy{cwd: dir, projectDir: dir, projectSlug: "shop", manifest: m, out: &out, planOnly: true, deployOne: func([]string) int { return 0 }}
	if code := plan.run(context.Background(), client2); code != 0 || len(client2.idleUpdates) != 0 || len(client2.crons) != 0 {
		t.Fatalf("plan-only run changed state: code=%d idle=%v crons=%v", code, client2.idleUpdates, client2.crons)
	}
}

func TestReconcileFunctionBucketEventsKeepsForeignRules(t *testing.T) {
	client := newFakeFunctionSetClient()
	client.buckets["shop-thumbs"] = []api.ObjectBucket{
		{ID: "b-uploads", Name: "uploads", Region: "eu-central", State: "ready"},
		{ID: "b-old", Name: "old", Region: "eu-central", State: "ready"},
	}
	foreign := api.ObjectNotificationRule{ID: "someone-else", Destination: "arn:gregale:sqs:eu-central:x:y/q", Events: []string{"s3:ObjectRemoved:*"}}
	client.notifications["shop-thumbs/b-uploads"] = []api.ObjectNotificationRule{foreign, {ID: "fn-shop-thumbs-stale", Events: []string{"s3:ObjectCreated:Put"}}}
	client.notifications["shop-thumbs/b-old"] = []api.ObjectNotificationRule{{ID: "fn-shop-thumbs-1", Events: []string{"s3:ObjectCreated:*"}}}
	events := []gregalemanifest.FunctionBucketEvent{{Bucket: "uploads", Events: []string{"s3:ObjectCreated:*"}, Prefix: "images/"}}
	account := "11111111-1111-4111-8111-111111111111"
	if err := reconcileFunctionBucketEvents(context.Background(), client, "shop-thumbs", testFunctionAppID, account, events); err != nil {
		t.Fatal(err)
	}
	got := client.notifications["shop-thumbs/b-uploads"]
	if len(got) != 2 || got[0].ID != "someone-else" || got[1].ID != "fn-shop-thumbs-1" || got[1].Prefix != "images/" {
		t.Fatalf("uploads rules = %+v", got)
	}
	if want := functionARN("eu-central", account, testFunctionAppID); got[1].Destination != want {
		t.Fatalf("destination = %q, want %q", got[1].Destination, want)
	}
	if rules := client.notifications["shop-thumbs/b-old"]; len(rules) != 0 {
		t.Fatalf("undeclared bucket keeps managed rules: %+v", rules)
	}

	// A second identical reconcile writes nothing.
	client.puts = nil
	if err := reconcileFunctionBucketEvents(context.Background(), client, "shop-thumbs", testFunctionAppID, account, events); err != nil {
		t.Fatal(err)
	}
	if len(client.puts) != 0 {
		t.Fatalf("idempotent reconcile wrote %v", client.puts)
	}
}

// A bucket managed through another app's grant may also be visible to the
// function; the cleanup pass must not strip the rules just written.
func TestReconcileFunctionBucketEventsThroughOwnerApp(t *testing.T) {
	client := newFakeFunctionSetClient()
	shared := api.ObjectBucket{ID: "b-shared", Name: "shared", Region: "eu-central", State: "ready"}
	client.buckets["shop-web"] = []api.ObjectBucket{shared}
	client.buckets["shop-thumbs"] = []api.ObjectBucket{shared}
	events := []gregalemanifest.FunctionBucketEvent{{Bucket: "shared", App: "shop-web", Events: []string{"s3:ObjectCreated:*"}}}
	if err := reconcileFunctionBucketEvents(context.Background(), client, "shop-thumbs", testFunctionAppID, "acct", events); err != nil {
		t.Fatal(err)
	}
	if want := []string{"shop-web/b-shared"}; !reflect.DeepEqual(client.puts, want) {
		t.Fatalf("puts = %v, want %v", client.puts, want)
	}
	if rules := client.notifications["shop-web/b-shared"]; len(rules) != 1 || rules[0].ID != "fn-shop-thumbs-1" {
		t.Fatalf("rules = %+v", rules)
	}
}

func TestReconcileFunctionBucketEventsUnknownBucket(t *testing.T) {
	client := newFakeFunctionSetClient()
	err := reconcileFunctionBucketEvents(context.Background(), client, "shop-thumbs", testFunctionAppID, "acct",
		[]gregalemanifest.FunctionBucketEvent{{Bucket: "missing", Events: []string{"s3:ObjectCreated:*"}}})
	if err == nil || !strings.Contains(err.Error(), "gregale add bucket") {
		t.Fatalf("error = %v", err)
	}
}

func TestReconcileFunctionWebhooks(t *testing.T) {
	client := newFakeFunctionSetClient()
	client.endpoints["shop-pay"] = []api.InboundWebhookEndpointResponse{
		{ID: "e1", Name: "stripe", Provider: "stripe", DeliveryPath: "/old"},
		{ID: "e2", Name: "legacy", Provider: "generic"},
	}
	hooks := []gregalemanifest.FunctionWebhook{
		{Name: "stripe", Provider: "stripe", SigningSecretEnv: "STRIPE_SECRET", DeliveryPath: "/stripe"},
		{Name: "github", Provider: "generic", SigningSecretEnv: "GH_SECRET"},
	}
	var out bytes.Buffer
	env := map[string]string{"GH_SECRET": "s3cret"}
	if err := reconcileFunctionWebhooks(context.Background(), client, &out, "shop-pay", hooks, func(k string) string { return env[k] }); err != nil {
		t.Fatal(err)
	}
	if want := []string{"shop-pay:e1:/stripe"}; !reflect.DeepEqual(client.updatedPaths, want) {
		t.Fatalf("updates = %v, want %v", client.updatedPaths, want)
	}
	if len(client.created) != 1 || client.created[0].Name != "github" || client.created[0].SigningSecret != "s3cret" {
		t.Fatalf("created = %+v", client.created)
	}
	if !strings.Contains(out.String(), "gwh_github") || !strings.Contains(out.String(), "shown only once") {
		t.Fatalf("endpoint URL not printed:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "not in gregale.yaml (kept): legacy") {
		t.Fatalf("undeclared endpoint not reported:\n%s", out.String())
	}
	if strings.Contains(out.String(), "s3cret") {
		t.Fatal("signing secret leaked into output")
	}

	missing := []gregalemanifest.FunctionWebhook{{Name: "new", Provider: "generic", SigningSecretEnv: "NEW_SECRET"}}
	if err := reconcileFunctionWebhooks(context.Background(), client, &out, "shop-pay", missing, func(string) string { return "" }); err == nil || !strings.Contains(err.Error(), "set NEW_SECRET") {
		t.Fatalf("missing secret error = %v", err)
	}
	// Code review of r91: a plain redeploy keeps the stored secret, so a
	// rotation made with `webhook inbound update` survives it.
	rotated := []gregalemanifest.FunctionWebhook{{Name: "stripe", Provider: "stripe", SigningSecretEnv: "STRIPE_SECRET", DeliveryPath: "/old"}}
	out.Reset()
	if err := reconcileFunctionWebhooks(context.Background(), client, &out, "shop-pay", rotated, func(k string) string {
		return map[string]string{"STRIPE_SECRET": "whsec_old"}[k]
	}); err != nil {
		t.Fatal(err)
	}
	if len(client.updatedSecrets) != 0 || !strings.Contains(out.String(), "signing secret kept; set GREGALE_APPLY_WEBHOOK_SECRETS=1") {
		t.Fatalf("plain redeploy secret updates = %v, output:\n%s", client.updatedSecrets, out.String())
	}
	// Prod hunt r91: a redeploy asked to apply a new signing secret applies it.
	out.Reset()
	if err := reconcileFunctionWebhooks(context.Background(), client, &out, "shop-pay", rotated, func(k string) string {
		return map[string]string{"STRIPE_SECRET": "whsec_new", "GREGALE_APPLY_WEBHOOK_SECRETS": "1"}[k]
	}); err != nil {
		t.Fatal(err)
	}
	if want := []string{"shop-pay:e1:whsec_new"}; !reflect.DeepEqual(client.updatedSecrets, want) {
		t.Fatalf("secret updates = %v, want %v", client.updatedSecrets, want)
	}
	if !strings.Contains(out.String(), "signing secret set from STRIPE_SECRET") || strings.Contains(out.String(), "whsec_new") {
		t.Fatalf("rotation output:\n%s", out.String())
	}
	changed := []gregalemanifest.FunctionWebhook{{Name: "legacy", Provider: "stripe", SigningSecretEnv: "S"}}
	if err := reconcileFunctionWebhooks(context.Background(), client, &out, "shop-pay", changed, func(string) string { return "" }); err == nil || !strings.Contains(err.Error(), "cannot change") {
		t.Fatalf("provider change error = %v", err)
	}
}

// ADR-1342: a function's build-shaping settings, env and secrets reach its
// app before its deployment is built; a new function's app is reserved
// first. min_instances follows the deploy.
func TestFunctionSetAppliesSettingsBeforeDeploy(t *testing.T) {
	manifest := `functions:
  - name: users
    root: f
    runtime: node24
    ram_mb: 512
    request_timeout_s: 120
    concurrency: 8
    min_instances: 1
    env:
      LOG_LEVEL: debug
    secrets_from_env: [DATABASE_URL, API_TOKEN]
`
	dir := writeFunctionProject(t, manifest, "f")
	m, _, _ := functionSetManifest(dir)
	client := newFakeFunctionSetClient()
	client.secrets["shop-users"] = map[string]string{"API_TOKEN": "kept"}
	var out bytes.Buffer
	d := functionSetDeploy{
		cwd: dir, projectDir: dir, projectSlug: "shop", manifest: m, out: &out,
		getenv: func(k string) string { return map[string]string{"DATABASE_URL": "postgres://db"}[k] },
		deployOne: func(args []string) int {
			if slices.Contains(args, "--create-only") {
				client.apps["shop-users"] = api.AppResponse{ID: testFunctionAppID, Slug: "shop-users", Type: "function", RAMMB: 256}
				client.eventLog = append(client.eventLog, "create:"+strings.Join(args, " "))
				return 0
			}
			client.eventLog = append(client.eventLog, "deploy")
			return 0
		},
	}
	if code := d.run(context.Background(), client); code != 0 {
		t.Fatalf("exit = %d\n%s", code, out.String())
	}
	want := []string{
		"create:--create-only --name shop-users --function --runtime node24 --handler handler.handler",
		"update:shop-users", "env:shop-users:LOG_LEVEL", "secret:shop-users:DATABASE_URL",
		"deploy", "update:shop-users",
	}
	if !reflect.DeepEqual(client.eventLog, want) {
		t.Fatalf("events = %q\nwant     %q", client.eventLog, want)
	}
	pre, post := client.updates["shop-users"][0], client.updates["shop-users"][1]
	if pre.RAMMB == nil || *pre.RAMMB != 512 || pre.RequestTimeoutS == nil || *pre.RequestTimeoutS != 120 ||
		pre.FunctionConcurrency == nil || *pre.FunctionConcurrency != 8 || pre.MinInstances != nil {
		t.Fatalf("pre-deploy update = %+v", pre)
	}
	if post.MinInstances == nil || *post.MinInstances != 1 || post.RAMMB != nil {
		t.Fatalf("post-deploy update = %+v", post)
	}
	if client.secrets["shop-users"]["API_TOKEN"] != "kept" || strings.Contains(out.String(), "postgres://db") {
		t.Fatalf("secrets = %v; output:\n%s", client.secrets, out.String())
	}

	// A secret neither exported nor already set stops the function before
	// it deploys.
	client.eventLog = nil
	d.getenv = func(string) string { return "" }
	client.secrets["shop-users"] = map[string]string{}
	if code := d.run(context.Background(), client); code != 1 {
		t.Fatalf("missing secret exit = %d", code)
	}
	if slices.Contains(client.eventLog, "deploy") || !strings.Contains(out.String(), "export DATABASE_URL") {
		t.Fatalf("deployed without its secret: %q\n%s", client.eventLog, out.String())
	}
}

// ADR-1342: a function's queue bindings push to it by default and match the
// manifest; its event triggers reach the trigger batch endpoint scoped to
// its app. An omitted queue_bindings leaves bindings alone.
func TestFunctionSetQueueBindingsAndEventTriggers(t *testing.T) {
	manifest := `functions:
  - name: worker
    root: f
    runtime: node24
    queue_bindings:
      - name: jobs
        queue_name: jobs
        max_concurrency: 4
    event_triggers:
      - source: billing.*
        type: invoice.paid
`
	dir := writeFunctionProject(t, manifest, "f")
	m, _, err := functionSetManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	client := newFakeFunctionSetClient()
	client.apps["shop-worker"] = api.AppResponse{ID: testFunctionAppID, Slug: "shop-worker", Type: "function"}
	client.bindings["shop-worker"] = []api.QueueBindingResponse{{ID: "old", Name: "stale", QueueName: "stale", Mode: "push", WorkloadClass: "http", Enabled: true, MaxConcurrency: 1}}
	var out bytes.Buffer
	d := functionSetDeploy{cwd: dir, projectDir: dir, projectSlug: "shop", manifest: m, out: &out,
		deployOne: func([]string) int { return 0 }}
	if code := d.run(context.Background(), client); code != 0 {
		t.Fatalf("exit = %d\n%s", code, out.String())
	}
	got := client.bindings["shop-worker"]
	if len(got) != 1 || got[0].Name != "jobs" || got[0].Mode != "push" || got[0].WorkloadClass != "http" || got[0].MaxConcurrency != 4 {
		t.Fatalf("bindings = %+v, want only push/http jobs with max_concurrency 4", got)
	}
	if len(client.batches) != 1 || client.batches[0].AppID != testFunctionAppID {
		t.Fatalf("batches = %+v", client.batches)
	}
	sent, err := gregalemanifest.ParseBytes([]byte(client.batches[0].ManifestYAML))
	if err != nil {
		t.Fatalf("batch manifest %q: %v", client.batches[0].ManifestYAML, err)
	}
	if len(sent.EventTriggers) != 1 || sent.EventTriggers[0].App != "shop-worker" || sent.EventTriggers[0].Source != "billing.*" || sent.EventTriggers[0].Type != "invoice.paid" {
		t.Fatalf("batch event triggers = %+v", sent.EventTriggers)
	}

	// --no-triggers skips both.
	client.batches = nil
	client.bindings["shop-worker"] = nil
	d.noTriggers = true
	if code := d.run(context.Background(), client); code != 0 {
		t.Fatalf("no-triggers exit = %d\n%s", code, out.String())
	}
	if len(client.batches) != 0 || len(client.bindings["shop-worker"]) != 0 {
		t.Fatalf("--no-triggers applied bindings %+v or batches %+v", client.bindings, client.batches)
	}

	// A rejected event trigger fails the function's configuration.
	d.noTriggers = false
	client.batchErr = "event_triggers: event work policy must exist on the target app"
	if code := d.run(context.Background(), client); code != 1 || !strings.Contains(out.String(), "work policy must exist") {
		t.Fatalf("batch error exit = %d\n%s", code, out.String())
	}

	// Without queue_bindings the app's bindings are left alone; an empty
	// list removes them.
	for _, tc := range []struct {
		name, section string
		want          int
	}{
		{"omitted", "", 1},
		{"empty", "    queue_bindings: []\n", 0},
	} {
		dir := writeFunctionProject(t, "functions:\n  - name: worker\n    root: f\n    runtime: node24\n"+tc.section, "f")
		m, _, _ := functionSetManifest(dir)
		client.batchErr = ""
		client.bindings["shop-worker"] = []api.QueueBindingResponse{{ID: "kept", Name: "manual", QueueName: "manual", Mode: "push", WorkloadClass: "http", Enabled: true, MaxConcurrency: 1}}
		d := functionSetDeploy{cwd: dir, projectDir: dir, projectSlug: "shop", manifest: m, out: &out,
			deployOne: func([]string) int { return 0 }}
		if code := d.run(context.Background(), client); code != 0 {
			t.Fatalf("%s: exit = %d\n%s", tc.name, code, out.String())
		}
		if len(client.bindings["shop-worker"]) != tc.want {
			t.Fatalf("%s: bindings = %+v, want %d", tc.name, client.bindings["shop-worker"], tc.want)
		}
	}
}

// prune_env makes env: a function's whole env; without it, keys the
// manifest drops stay.
func TestFunctionSetPruneEnv(t *testing.T) {
	for _, tc := range []struct {
		name, prune string
		want        []string
	}{
		{"keeps dropped keys", "", []string{"HAND_SET", "LOG_LEVEL", "OLD"}},
		{"prunes dropped keys", "    prune_env: true\n", []string{"LOG_LEVEL"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			manifest := "functions:\n  - name: users\n    root: f\n    runtime: node24\n    env:\n      LOG_LEVEL: debug\n" + tc.prune
			dir := writeFunctionProject(t, manifest, "f")
			m, _, _ := functionSetManifest(dir)
			client := newFakeFunctionSetClient()
			client.apps["shop-users"] = api.AppResponse{ID: testFunctionAppID, Slug: "shop-users", Type: "function"}
			client.env["shop-users"] = map[string]string{"OLD": "1", "HAND_SET": "2", "LOG_LEVEL": "info"}
			var out bytes.Buffer
			d := functionSetDeploy{cwd: dir, projectDir: dir, projectSlug: "shop", manifest: m, out: &out,
				deployOne: func([]string) int { return 0 }}
			if code := d.run(context.Background(), client); code != 0 {
				t.Fatalf("exit = %d\n%s", code, out.String())
			}
			if got := slices.Sorted(maps.Keys(client.env["shop-users"])); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("env keys = %v, want %v\n%s", got, tc.want, out.String())
			}
			if client.env["shop-users"]["LOG_LEVEL"] != "debug" {
				t.Fatalf("LOG_LEVEL = %q", client.env["shop-users"]["LOG_LEVEL"])
			}
			if tc.prune != "" && !strings.Contains(out.String(), "removed env OLD from shop-users") {
				t.Fatalf("pruning not reported:\n%s", out.String())
			}
		})
	}
}

// ADR-1342: routes become kind=route edge rules on the entry function's
// hosts, most specific first; managed rules the manifest drops are removed
// and other rules are kept.
func TestFunctionSetReconcilesRoutes(t *testing.T) {
	manifest := `functions:
  - name: web
    root: fw
    runtime: node24
    entry: true
  - name: users
    root: fu
    runtime: node24
    routes: ["/users/*"]
  - name: admin
    root: fa
    runtime: node24
    routes: ["/users/admin/*"]
`
	dir := writeFunctionProject(t, manifest, "fw", "fu", "fa")
	m, _, _ := functionSetManifest(dir)
	client := newFakeFunctionSetClient()
	for _, slug := range []string{"shop-web", "shop-users", "shop-admin"} {
		client.apps[slug] = api.AppResponse{ID: "id-" + slug, Slug: slug, Type: "function", URL: "https://" + slug + ".gregale.app"}
	}
	client.domains = []api.CustomDomainResponse{
		{Domain: "Shop.Example.com", AppID: "id-shop-web", Verified: true},
		{Domain: "pending.example.com", AppID: "id-shop-web"},
		{Domain: "other.example.com", AppID: "id-shop-users", Verified: true},
	}
	client.rules["shop-web"] = []api.EdgeRuleResponse{
		{ID: "mine", Name: "by hand", Kind: "route", MatchHost: "shop-web.gregale.app", MatchPath: "/x/*"},
		{ID: "stale", Name: "functions:old", Kind: "route", MatchHost: "shop-web.gregale.app", MatchPath: "/old/*", Priority: 500},
	}
	client.rules["shop-users"] = []api.EdgeRuleResponse{{ID: "moved", Name: "functions:users", Kind: "route", MatchHost: "x", MatchPath: "/users/*"}}
	var out bytes.Buffer
	d := functionSetDeploy{cwd: dir, projectDir: dir, projectSlug: "shop", manifest: m, out: &out, deployOne: func([]string) int { return 0 }}
	if code := d.run(context.Background(), client); code != 0 {
		t.Fatalf("exit = %d\n%s", code, out.String())
	}
	type got struct {
		host, path, target string
		priority           int
	}
	var rules []got
	for _, rule := range client.rules["shop-web"] {
		var action api.EdgeRuleRouteAction
		_ = json.Unmarshal(rule.Action, &action)
		rules = append(rules, got{rule.MatchHost, rule.MatchPath, action.TargetAppSlug, rule.Priority})
	}
	want := []got{
		{"shop-web.gregale.app", "/x/*", "", 0},
		{"shop-web.gregale.app", "/users/admin/*", "shop-admin", 500},
		{"shop.example.com", "/users/admin/*", "shop-admin", 500},
		{"shop-web.gregale.app", "/users/*", "shop-users", 501},
		{"shop.example.com", "/users/*", "shop-users", 501},
	}
	if !reflect.DeepEqual(rules, want) {
		t.Fatalf("entry rules = %+v\nwant %+v", rules, want)
	}
	if len(client.rules["shop-users"]) != 0 {
		t.Fatalf("managed rule left on a non-entry app: %+v", client.rules["shop-users"])
	}

	// A second deploy with nothing changed writes no rules.
	client.ruleLog = nil
	if code := d.run(context.Background(), client); code != 0 || len(client.ruleLog) != 0 {
		t.Fatalf("idempotent run: exit %d, rule writes %v", code, client.ruleLog)
	}
}

// ADR-20261111150000 §2: before each function's build, the deploy binds it to
// its siblings and its `calls:` apps under the declared policy and sets the
// GREGALE_FUNCTIONS map its typed client reads.
func TestFunctionSetBindsSiblingsForTypedClients(t *testing.T) {
	manifest := "functions:\n  - name: web\n    root: w\n    runtime: node24\n    calls: [billing-api]\n  - name: users\n    root: u\n    runtime: node24\n"
	dir := writeFunctionProject(t, manifest, "w", "u")
	m, _, _ := functionSetManifest(dir)
	client := newFakeFunctionSetClient()
	for _, slug := range []string{"shop-web", "shop-users"} {
		client.apps[slug] = api.AppResponse{ID: testFunctionAppID, Slug: slug, Type: "function", ServiceBindingPolicy: api.ServiceBindingPolicyAccount}
	}
	var out bytes.Buffer
	d := functionSetDeploy{cwd: dir, projectDir: dir, projectSlug: "shop", manifest: m, out: &out,
		deployOne: func([]string) int { return 0 }}
	if code := d.run(context.Background(), client); code != 0 {
		t.Fatalf("exit = %d\n%s", code, out.String())
	}
	for slug, want := range map[string][]string{"shop-web": {"billing-api", "shop-users"}, "shop-users": {"shop-web"}} {
		var bound *api.UpdateAppRequest
		for i, u := range client.updates[slug] {
			if u.ServiceBindingTargets != nil {
				bound = &client.updates[slug][i]
			}
		}
		if bound == nil || !slices.Equal(*bound.ServiceBindingTargets, want) || bound.ServiceBindingPolicy == nil || *bound.ServiceBindingPolicy != api.ServiceBindingPolicyDeclared {
			t.Errorf("%s bindings = %+v, want %v under the declared policy", slug, bound, want)
		}
	}
	callables := func(slug string) map[string]string {
		for _, u := range client.updates[slug] {
			if u.FunctionCallables != nil {
				return *u.FunctionCallables
			}
		}
		return nil
	}
	if got := callables("shop-web"); !maps.Equal(got, map[string]string{"billing-api": "billing-api", "users": "shop-users"}) {
		t.Errorf("shop-web function_callables = %v", got)
	}
	if got := callables("shop-users"); !maps.Equal(got, map[string]string{"web": "shop-web"}) {
		t.Errorf("shop-users function_callables = %v", got)
	}
	if len(client.env["shop-web"]) != 0 {
		t.Errorf("GREGALE_FUNCTIONS must not be written as user env: %v", client.env["shop-web"])
	}
}

// ADR-20261111150000 §1: the deploy sets each function's input schema from
// gregale.yaml before its build.
func TestFunctionSetSetsInputSchema(t *testing.T) {
	manifest := "functions:\n  - name: users\n    root: u\n    runtime: node24\n    input:\n      type: object\n      required: [email]\n"
	dir := writeFunctionProject(t, manifest, "u")
	m, _, _ := functionSetManifest(dir)
	client := newFakeFunctionSetClient()
	client.apps["shop-users"] = api.AppResponse{ID: testFunctionAppID, Slug: "shop-users", Type: "function"}
	var out bytes.Buffer
	d := functionSetDeploy{cwd: dir, projectDir: dir, projectSlug: "shop", manifest: m, out: &out,
		deployOne: func([]string) int { return 0 }}
	if code := d.run(context.Background(), client); code != 0 {
		t.Fatalf("exit = %d\n%s", code, out.String())
	}
	var got json.RawMessage
	for _, u := range client.updates["shop-users"] {
		if u.FunctionInputSchema != nil {
			got = *u.FunctionInputSchema
		}
	}
	if !jsonEqual(got, json.RawMessage(`{"type":"object","required":["email"]}`)) {
		t.Fatalf("function_input_schema = %s", got)
	}
}

// A schema the config no longer declares is cleared with {}; an unchanged one
// is not rewritten.
func TestFunctionInputSchemaUpdate(t *testing.T) {
	schema := json.RawMessage(`{"type":"object"}`)
	for _, tc := range []struct {
		name              string
		current, declared json.RawMessage
		want              string
		set               bool
	}{
		{"neither", nil, nil, "", false},
		{"new", nil, schema, `{"type":"object"}`, true},
		{"same up to spacing", json.RawMessage(`{ "type": "object" }`), schema, "", false},
		{"changed", json.RawMessage(`{"type":"array"}`), schema, `{"type":"object"}`, true},
		{"dropped", schema, nil, `{}`, true},
	} {
		got, set := functionInputSchemaUpdate(tc.current, tc.declared)
		if set != tc.set || string(got) != tc.want {
			t.Errorf("%s: got %s %v, want %s %v", tc.name, got, set, tc.want, tc.set)
		}
	}
}

// ADR-20261111150000 §1: `gregale function types` writes each function's
// typed client, --check fails once a schema changes, and a deploy refreshes a
// file the author already generated.
func TestFunctionTypesWriteCheckAndDeployRefresh(t *testing.T) {
	manifest := "functions:\n  - name: web\n    root: w\n    runtime: node24\n  - name: users\n    root: u\n    runtime: node24\n    input:\n      type: object\n      required: [email]\n      properties:\n        email: {type: string}\n"
	dir := writeFunctionProject(t, manifest, "w", "u")
	var out bytes.Buffer
	if code := cmdFunctionTypes([]string{"--path", dir}, &out); code != 0 {
		t.Fatalf("types exit %d\n%s", code, out.String())
	}
	webTypes := filepath.Join(dir, "w", gregalemanifest.NodeFunctionTypesFile)
	got, err := os.ReadFile(webTypes)
	if err != nil || !strings.Contains(string(got), "export type UsersInput = {\n  email: string;\n};") {
		t.Fatalf("web types = %s, %v", got, err)
	}
	out.Reset()
	if code := cmdFunctionTypes([]string{"--path", dir, "--check"}, &out); code != 0 {
		t.Fatalf("fresh --check exit %d\n%s", code, out.String())
	}
	changed := strings.Replace(manifest, "email: {type: string}", "email: {type: string}\n        age: {type: integer}", 1)
	if err := os.WriteFile(filepath.Join(dir, "gregale.yaml"), []byte(changed), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if code := cmdFunctionTypes([]string{"--path", dir, "--check"}, &out); code == 0 || !strings.Contains(out.String(), "out of date") {
		t.Fatalf("stale --check exit %d\n%s", code, out.String())
	}
	m, _, _ := functionSetManifest(dir)
	client := newFakeFunctionSetClient()
	for _, slug := range []string{"shop-web", "shop-users"} {
		client.apps[slug] = api.AppResponse{ID: testFunctionAppID, Slug: slug, Type: "function"}
	}
	d := functionSetDeploy{cwd: dir, projectDir: dir, projectSlug: "shop", manifest: m, out: &out, deployOne: func([]string) int { return 0 }}
	if code := d.run(context.Background(), client); code != 0 {
		t.Fatalf("deploy exit %d\n%s", code, out.String())
	}
	if got, _ := os.ReadFile(webTypes); !strings.Contains(string(got), "age?: number;") {
		t.Fatalf("deploy did not refresh the existing types:\n%s", got)
	}
}

// ADR-20261113120824 §1: a functions-project deploy hands each workflow
// function's code workflow to that function's deploy; other members send an
// empty set (removing a workflow turned off), and a gregale.yaml beside the
// function still wins.
func TestFunctionSetHandsWorkflowsToMemberDeploys(t *testing.T) {
	dir := writeFunctionProject(t, "functions:\n  - name: orders\n    root: fo\n    runtime: node24\n    workflow: {timeout: 45s}\n  - name: web\n    root: fw\n    runtime: node24\n", "fo", "fw")
	if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"dependencies":{"@gregale/sdk-node":"*"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	m, _, err := functionSetManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	holder := &functionSetWorkflows{}
	d := functionSetDeploy{cwd: dir, projectDir: dir, projectSlug: "shop", manifest: m, workflows: holder}
	planned, err := d.plan()
	if err != nil {
		t.Fatal(err)
	}
	if err := d.recordWorkflows(planned); err != nil {
		t.Fatal(err)
	}
	ctx := withFunctionSetWorkflows(withFunctionSetMember(context.Background()), holder)
	orders := memberWorkflows(ctx, "shop-orders", nil)
	if len(orders) != 1 || orders[0].Name != "orders" || orders[0].Code == nil || orders[0].Code.Path != "/" || orders[0].Code.Timeout != 45*time.Second {
		t.Fatalf("orders workflows = %+v", orders)
	}
	if web := memberWorkflows(ctx, "shop-web", nil); web == nil || len(web) != 0 {
		t.Fatalf("web workflows = %#v, want an explicit empty set", web)
	}
	own := []api.WorkflowSpec{{Name: "mine"}}
	if got := memberWorkflows(ctx, "shop-orders", own); len(got) != 1 || got[0].Name != "mine" {
		t.Fatalf("a gregale.yaml beside the function lost: %+v", got)
	}
	if got := memberWorkflows(context.Background(), "shop-orders", nil); got != nil {
		t.Fatalf("a plain deploy got %+v", got)
	}

	if err := os.Remove(filepath.Join(dir, "package.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := d.plan(); err == nil || !strings.Contains(err.Error(), "@gregale/sdk-node") {
		t.Fatalf("plan without the SDK = %v", err)
	}
}

// Prod hunt r167, r175: one function's configuration failure stopped the rest
// of the set, and a new webhook's URL was lost in the build output above it.
func TestFunctionSetContinuesPastConfigurationFailures(t *testing.T) {
	manifest := `functions:
  - name: hooks
    root: fa
    runtime: node24
    webhooks:
      - name: github
        provider: generic
        signing_secret_env: GH_SECRET
        delivery_path: /github
  - name: thumbs
    root: fb
    runtime: node24
    bucket_events:
      - bucket: uploads
        events: ["s3:ObjectCreated:*"]
  - name: keyed
    root: fc
    runtime: node24
    secrets_from_env: [API_TOKEN]
  - name: last
    root: fd
    runtime: node24
`
	dir := writeFunctionProject(t, manifest, "fa", "fb", "fc", "fd")
	m, _, _ := functionSetManifest(dir)
	client := newFakeFunctionSetClient()
	for _, slug := range []string{"shop-hooks", "shop-thumbs", "shop-keyed", "shop-last"} {
		client.apps[slug] = api.AppResponse{ID: testFunctionAppID, Slug: slug, Type: "function"}
	}
	var out bytes.Buffer
	var deployed []string
	d := functionSetDeploy{
		cwd: dir, projectDir: dir, projectSlug: "shop", manifest: m, out: &out,
		getenv: func(k string) string { return map[string]string{"GH_SECRET": "s3cret"}[k] },
		deployOne: func(args []string) int {
			deployed = append(deployed, argValue(args, "--name"))
			return 0
		},
	}
	if code := d.run(context.Background(), client); code != 1 {
		t.Fatalf("exit = %d, want 1\n%s", code, out.String())
	}
	if want := []string{"shop-hooks", "shop-thumbs", "shop-last"}; !reflect.DeepEqual(deployed, want) {
		t.Fatalf("deployed %v, want %v\n%s", deployed, want, out.String())
	}
	text := out.String()
	warned, built := strings.Index(text, `bucket "uploads" does not exist on shop-thumbs`), strings.Index(text, "[1/4]")
	if warned < 0 || built < 0 || warned > built {
		t.Errorf("the missing bucket was not named before the first build:\n%s", text)
	}
	for _, line := range []string{"Deployed, configuration failed: shop-thumbs", "Not deployed, settings failed: shop-keyed", "Routes were not changed"} {
		if !strings.Contains(text, line) {
			t.Errorf("summary lacks %q:\n%s", line, text)
		}
	}
	if _, summary, ok := strings.Cut(text, "New webhook URLs"); !ok || !strings.Contains(summary, "gwh_github") || strings.Contains(text, "s3cret") {
		t.Errorf("the summary does not repeat the webhook URL:\n%s", text)
	}
}
