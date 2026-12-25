package capgate

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/productcap"
)

// adr: 20261224183000 — a customer with no operator rule must be able to run
// a queue end to end. The send routes used to belong to the preview
// application-messaging capability, which left queues nobody could send to,
// and the production journeys run on an account that has every flag, so only
// this test sees such a gap.
func TestQueuePathIsReleasedByTierDefaults(t *testing.T) {
	catalog, err := productcap.Load()
	if err != nil {
		t.Fatal(err)
	}
	g := New(catalog, nil)
	subject := platformflags.Subject{AccountID: "00000000-0000-4000-8000-000000000001", Plan: "hobby"}
	for _, app := range []string{"/v1/apps/worker", "/v1/orgs/acme/apps/worker"} {
		for _, path := range []string{
			"/queues/send", "/queues/send-batch",
			"/queue-bindings", "/queue-bindings/b1", "/queue-bindings/b1/status",
			"/queues/jobs/leases", "/queues/jobs/leases:ack", "/queues/jobs/leases:nack", "/queues/jobs/leases:extend",
			"/queues/state", "/queues/peek", "/queues/receive", "/queues/r1/ack",
			"/queues/dead_letter", "/queues/dead_letter/r1/replay",
		} {
			if !g.Allowed(app+path, subject) {
				t.Errorf("%s%s is refused (owner %q); queues are beta", app, path, g.owner(app+path))
			}
		}
	}
	for _, path := range []string{"/v1/apps/worker/queue-workload", "/v1/apps/worker/scaling"} {
		if !g.Allowed(path, subject) {
			t.Errorf("%s is refused (owner %q); queues are beta", path, g.owner(path))
		}
	}
	if setting, capability, refused := g.RefusedSetting([]string{
		"manifest.queue_bindings", "manifest.worker", "app.execution_mode=worker", "app.worker_replicas", "app.scaling_policy",
	}, subject); refused {
		t.Errorf("%s is refused by %s; a worker cannot deploy", setting, capability)
	}
	// The app inbox and outbox stay in preview.
	for _, path := range []string{"/v1/apps/worker/inbox", "/v1/apps/worker/outbox"} {
		if g.Allowed(path, subject) {
			t.Errorf("%s is released; application messaging is preview", path)
		}
	}
}
