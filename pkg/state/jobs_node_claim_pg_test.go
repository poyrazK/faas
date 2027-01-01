// adr: 20261110210000 — a managed job carries its app's secrets, so only the
// schedd of the app's owner node claims its tasks.

package state_test

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/state"
)

func TestPg_Jobs_ClaimBatchForNodeLeavesManagedJobsToTheAppOwner(t *testing.T) {
	s, pool, ctx := pgJobsStoreWithPool(t)
	managed, managedRun, _ := pgJobsSeed(t, s, ctx, "claim-managed")
	plain, plainRun, _ := pgJobsSeed(t, s, ctx, "claim-plain")
	if _, err := pool.Exec(ctx, `update jobs set image_materialization_status = 'ready', image_storage_key = 'jobs/x.ext4',
		image_resolved_digest = 'registry.example/x@sha256:' || repeat('d', 64) where id = any($1::uuid[])`,
		[]string{managed.ID, plain.ID}); err != nil {
		t.Fatal(err)
	}
	project, err := s.CreateProject(ctx, state.Project{AccountID: managed.AccountID, Slug: "claim-managed"})
	if err != nil {
		t.Fatal(err)
	}
	app, err := s.CreateApp(ctx, state.App{AccountID: managed.AccountID, ProjectID: project.ID, Slug: "claim-managed", WorkloadName: "claim-managed",
		Type: state.AppTypeFunction, WorkloadClass: state.WorkloadClassHTTP})
	if err != nil {
		t.Fatal(err)
	}
	environment, err := s.CreateProjectEnvironment(ctx, state.ProjectEnvironment{AccountID: managed.AccountID, ProjectID: project.ID, Slug: "claims"})
	if err != nil {
		t.Fatal(err)
	}
	// A binding must match its Job: recurring, same image, command and schedule.
	if _, err := pool.Exec(ctx, `update jobs set kind = 'recurring', cron_schedule = '0 3 * * *' where id = $1`, managed.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `insert into app_environment_workload_intents (account_id, app_id, environment_id, job_id, source, runtime, schedule, variables)
		select account_id, $2, $3, id, jsonb_build_object('kind', 'image', 'image', image_ref), jsonb_build_object('execution_mode', 'job', 'entrypoint', to_jsonb(command)),
			jsonb_build_object('cron', cron_schedule, 'timezone', cron_timezone), env_overrides from jobs where id = $1`,
		managed.ID, app.ID, environment.ID); err != nil {
		t.Fatal(err)
	}
	owner, peer := completionNode(t, s, state.NodeLifecycleActive), completionNode(t, s, state.NodeLifecycleActive)
	claims := func(nodeID string) (managed, plain bool) {
		t.Helper()
		tasks, err := s.JobTaskClaimBatchForNode(ctx, nodeID, 100)
		if err != nil {
			t.Fatal(err)
		}
		for _, task := range tasks {
			managed = managed || task.RunID == managedRun.ID
			plain = plain || task.RunID == plainRun.ID
		}
		return managed, plain
	}

	if m, p := claims(peer.ID); !m || !p {
		t.Fatalf("an unowned app's job on any node = %v, %v", m, p)
	}
	if err := s.SetAppNodeID(ctx, app.ID, owner.ID); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, node string
		managed    bool
	}{{"owner", owner.ID, true}, {"peer", peer.ID, false}, {"no node", "", true}} {
		if m, p := claims(tc.node); m != tc.managed || !p {
			t.Errorf("%s claims managed, plain = %v, %v; want %v, true", tc.name, m, p, tc.managed)
		}
	}
}
