package sched_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sched"
)

// A session goes to the node holding its warm snapshot while that node has
// CPU to spare, and elsewhere once a peer has more than twice as much.
func TestSandboxPlacementPrefersTheWarmSnapshotsNode(t *testing.T) {
	plain := func(*sched.SandboxAdmission) {}
	template := func(a *sched.SandboxAdmission) { a.ImageKey = build1 }
	docker := func(a *sched.SandboxAdmission) { a.Docker, a.RAMMB = true, api.SandboxDockerRAMMBMin }
	dockerless := func(a *sched.SandboxAdmission) { a.RAMMB = api.SandboxDockerRAMMBMin }
	for _, tc := range []struct {
		name        string
		first, next func(*sched.SandboxAdmission)
		// busyMillicores is what the holder runs besides, of its overcommitted
		// 20 vCPU.
		busyMillicores int
		stay, restore  bool
	}{
		{name: "preset", first: plain, next: plain, busyMillicores: 4000, stay: true, restore: true},
		{name: "template", first: template, next: template, busyMillicores: 4000, stay: true, restore: true},
		{name: "docker takes the machine without docker", first: dockerless, next: docker, busyMillicores: 4000, stay: true, restore: true},
		{name: "a much busier holder yields", first: plain, next: plain, busyMillicores: 12000 * api.CPUOvercommit},
		{name: "a rebuilt template has no snapshot", first: template,
			next: func(a *sched.SandboxAdmission) { a.ImageKey = build2 }, busyMillicores: 4000},
		{name: "another account's template", first: template,
			next: func(a *sched.SandboxAdmission) { a.ImageKey, a.AccountID = build1, "other" }, busyMillicores: 4000},
		{name: "a pinned template build takes no snapshot", first: template,
			next: func(a *sched.SandboxAdmission) { a.ImageKey, a.PinnedTemplateBuild = build1, true }, busyMillicores: 4000},
		{name: "a resume restores its own capture", first: plain, next: func(a *sched.SandboxAdmission) {
			a.Persistent, a.Resume = true, &sched.SandboxResume{Snapshot: sched.AgentRunSnapshot{StorageKey: "snap/own/mem"}}
		}, busyMillicores: 4000, restore: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner, router, ledger := prewarmFixture(t, true, nil)
			n := 0
			session := func(edit func(*sched.SandboxAdmission)) (string, sched.SandboxSpec) {
				t.Helper()
				n++
				a := sandboxAdmission()
				a.SandboxID = fmt.Sprintf("11111111-2222-3333-4444-%012d", n)
				edit(&a)
				var node string
				if err := runner.RunSandbox(context.Background(), a, func(p sched.AgentRunPlacement) error { node = p.NodeID; return nil },
					sched.SandboxHooks{Booted: func(context.Context, sched.SandboxBooted) error { return nil }}, make(chan sched.SandboxControl)); err != nil {
					t.Fatal(err)
				}
				return node, router.lastSpec()
			}
			holder, _ := session(tc.first)
			waitForCapture(t, router, ledger)
			if err := ledger.Admit(sched.Request{Instance: "busy", Kind: sched.KindAgentRun, Plan: api.PlanScale, NodeID: holder,
				NodeCeilingMB: 47600, RAMMB: 256, VCPU: 1, CPUMillicores: tc.busyMillicores}); err != nil {
				t.Fatal(err)
			}
			node, spec := session(tc.next)
			if (node == holder) != tc.stay || (spec.Snapshot != nil) != tc.restore {
				t.Fatalf("placed on the holder %t with a snapshot %t, want %t and %t", node == holder, spec.Snapshot != nil, tc.stay, tc.restore)
			}
		})
	}
}

// waitForCapture waits for the first capture to fill its slot, which it does
// before it releases its reservation.
func waitForCapture(t *testing.T, router *snapRouter, ledger *sched.NodeLedger) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if got := router.captures(); len(got) == 1 && !ledger.ResidentFor(got[0].spec.Instance) {
			return
		}
	}
	t.Fatal("the first session's shape was not captured")
}
