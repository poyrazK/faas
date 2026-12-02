package state_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/state"
)

// TestPgProjectEnvironmentDeleteNotifiesRetiredDeployments reproduces prod
// 2026-12-02: deleting an environment branch superseded its live deployment
// in SQL without publishing deployment_changed, so schedd never drained the
// deployment's instances and they kept running. The retirement must publish
// status=superseded in the same commit, as a canary's retired sibling does.
func TestPgProjectEnvironmentDeleteNotifiesRetiredDeployments(t *testing.T) {
	store, pool, ctx := pgStoreWithPool(t)
	f := seedRuntimeAppEnv(t, store)
	stage := f.deployments["stage"].ID
	if err := store.MarkDeploymentLive(ctx, stage); err != nil {
		t.Fatal(err)
	}
	listener, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Release()
	if _, err := listener.Exec(ctx, `listen deployment_changed`); err != nil {
		t.Fatal(err)
	}

	if err := store.DeleteProjectEnvironment(state.WithEnvironmentDeleteRetiresDeployments(ctx), f.account.ID, f.project.ID, "stage"); err != nil {
		t.Fatalf("confirmed delete refused: %v", err)
	}

	waitCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	for {
		notification, err := listener.Conn().WaitForNotification(waitCtx)
		if err != nil {
			t.Fatalf("no deployment_changed status=superseded for the retired deployment %s: %v", stage, err)
		}
		var payload struct {
			AppID        string `json:"app_id"`
			DeploymentID string `json:"deployment_id"`
			Status       string `json:"status"`
		}
		if json.Unmarshal([]byte(notification.Payload), &payload) != nil {
			continue
		}
		if payload.DeploymentID == stage && payload.Status == string(state.DeploySuperseded) && payload.AppID == f.app.ID {
			return
		}
	}
}
