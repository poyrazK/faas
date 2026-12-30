// adr: 20261112140000
package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
)

type fakePostgresChangesClient struct {
	put       []api.PutPostgresChangesRequest
	putErr    error
	deleted   []string
	response  api.PostgresChangesResponse
	connected []string
}

func (f *fakePostgresChangesClient) PutPostgresChanges(_ context.Context, _ string, req api.PutPostgresChangesRequest, _ ...string) (api.PostgresChangesResponse, error) {
	f.put = append(f.put, req)
	return f.response, f.putErr
}
func (f *fakePostgresChangesClient) GetPostgresChanges(context.Context, string) (api.PostgresChangesResponse, error) {
	return f.response, nil
}
func (f *fakePostgresChangesClient) DeletePostgresChanges(_ context.Context, _ string, deployment ...string) error {
	f.deleted = append(f.deleted, deployment...)
	return nil
}
func (f *fakePostgresChangesClient) CompletePostgresChangesInstall(_ context.Context, _, _ string, raw string) error {
	f.connected = append(f.connected, raw)
	return nil
}

func TestPinnedPostgresChangesInstallRejectsChangedTargetBeforeConnecting(t *testing.T) {
	const ownerEnv = "GREGALE_TEST_PINNED_POSTGRES_OWNER"
	t.Setenv(ownerEnv, "intentionally invalid database URL")
	target := postgresChangesInstallTarget{
		deploymentID: "11111111-1111-4111-8111-111111111111",
		captureID:    "22222222-2222-4222-8222-222222222222",
	}
	for _, pending := range []*api.PostgresChangesPendingInstall{
		nil,
		{DeploymentID: "33333333-3333-4333-8333-333333333333", CaptureID: target.captureID},
		{DeploymentID: target.deploymentID, CaptureID: "44444444-4444-4444-8444-444444444444"},
	} {
		client := &fakePostgresChangesClient{response: api.PostgresChangesResponse{PendingInstall: pending}}
		err := installPostgresChanges(t.Context(), client, "alpha", ownerEnv, target)
		if err == nil || !strings.Contains(err.Error(), "no longer matches this deployment and capture") {
			t.Fatalf("unexpected install result for %v: %v", pending, err)
		}
	}
}

func writePostgresChangesManifest(t *testing.T, block string) string {
	t.Helper()
	dir := t.TempDir()
	body := "schema_version: 1\nworker:\n  scale: { min: 0, max: 1, metric: queue_depth, target: 100 }\nqueue_bindings:\n  - name: order-changes\n    queue_name: order-changes\n" + block
	if err := os.WriteFile(filepath.Join(dir, "gregale.yaml"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestDeployManifestPostgresChanges(t *testing.T) {
	ctx := t.Context()
	managed := writePostgresChangesManifest(t, `postgres_changes:
  database: shop
  queue_name: order-changes
  poll_interval: 5m
  feeds: [{name: orders, table: public.orders, columns: [id, status]}]
`)
	step, err := readDeployPostgresChanges(managed)
	if err != nil {
		t.Fatal(err)
	}
	session := &savedDeploySession{path: filepath.Join(t.TempDir(), "deploy.json"), record: deploySessionRecord{
		AppID: "app-id", AppSlug: "app", DeploymentID: "dep", PostgresChanges: step,
	}}
	client := &fakePostgresChangesClient{response: api.PostgresChangesResponse{Managed: true, Database: "shop", QueueName: "order-changes"}}
	deployment := api.DeploymentResponse{ID: "dep", AppID: "app-id", Status: "building", TrafficPercent: 100}
	if err := session.applyActivatedPostgresChanges(ctx, client, deployment); err != nil || len(client.put) != 0 {
		t.Fatalf("building deployment changed capture: %v %+v", err, client.put)
	}
	deployment.Status, deployment.RolloutState = statusLive, "rolling_out"
	if err := session.applyActivatedPostgresChanges(ctx, client, deployment); err != nil || len(client.put) != 0 {
		t.Fatalf("in-progress rollout changed capture: %v %+v", err, client.put)
	}
	deployment.RolloutState = rolloutStateComplete
	client.putErr = errors.New("configuration temporarily unavailable")
	if err := session.applyActivatedPostgresChanges(ctx, client, deployment); err == nil || step.Done {
		t.Fatalf("failed capture was marked complete: %v", err)
	}
	client.putErr = nil
	if err := session.applyActivatedPostgresChanges(ctx, client, deployment); err != nil || !step.Done {
		t.Fatalf("capture did not complete on retry: %v", err)
	}
	if len(client.put) != 2 || client.put[1].Database != "shop" || client.put[1].PollIntervalSeconds != 300 {
		t.Fatalf("sent %+v", client.put)
	}

	absent, err := readDeployPostgresChanges(writePostgresChangesManifest(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	if absent != nil || (&deployPostgresChangesStep{}).pending() || len(client.deleted) != 0 {
		t.Fatalf("empty declarations and old retirement journal entries must leave retirement to the server")
	}

	selfManaged := writePostgresChangesManifest(t, `postgres_changes:
  connection_url_env: GREGALE_TEST_ORDERS_URL_UNSET
  queue_name: order-changes
  feeds: [{name: orders, table: orders, columns: [id]}]
`)
	t.Setenv("GREGALE_TEST_ORDERS_URL_UNSET", "")
	local, err := readDeployPostgresChanges(selfManaged)
	if err != nil {
		t.Fatal(err)
	}
	pending := &fakePostgresChangesClient{response: api.PostgresChangesResponse{
		PendingInstall: &api.PostgresChangesPendingInstall{CaptureID: "00000000-0000-0000-0000-000000000001"},
	}}
	if done, err := local.apply(ctx, pending, "app", "dep"); err != nil || done || len(pending.connected) != 0 {
		t.Fatalf("self-managed without owner URL: done=%t err=%v", done, err)
	}
}
func TestRedactPostgresError(t *testing.T) {
	err := redactPostgresError(errors.New(`failed to connect to user=postgres password=s3cr3t host=db`), "postgres://postgres:s3cr3t@db/shop")
	if strings.Contains(err.Error(), "s3cr3t") {
		t.Fatalf("password leaked: %v", err)
	}
}

// A captured change with nobody to read it waits without an error, so apply
// names the missing consumer; a deploy may still be about to create it.
func TestApplyPostgresChangesWarnsAboutAMissingConsumer(t *testing.T) {
	spec := &gregalemanifest.PostgresChangesSpec{Database: "shop", QueueName: "order-changes",
		Feeds: []api.PostgresChangeFeed{{Name: "orders", Table: "public.orders", Columns: []string{"id"}}}}
	client := &fakePostgresChangesClient{response: api.PostgresChangesResponse{Managed: true, Database: "shop", QueueName: "order-changes",
		DeliveryIssue: &api.PostgresChangesDeliveryIssue{Code: api.PostgresChangesQueueConsumerMissing, Message: "no enabled consumer for queue order-changes"}}}
	for _, explicit := range []bool{true, false} {
		stderr, restore := captureStderr(t)
		err := applyPostgresChanges(t.Context(), client, "orders-worker", spec, "", explicit)
		restore()
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(stderr.String(), "no enabled consumer"); got != explicit {
			t.Fatalf("explicit=%v warned=%v: %q", explicit, got, stderr.String())
		}
	}
}
