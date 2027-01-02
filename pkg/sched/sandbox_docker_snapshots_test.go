// adr: 20261207161113 §13 — Docker sessions have a warm snapshot shape of
// their own, restore the plain shape's until it is captured, and never leave
// it to a session without Docker.
package sched_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/sched"
)

func TestSandboxDockerShape(t *testing.T) {
	runner, router, ledger := snapshotFixture(t, true)
	n := 0
	session := func(docker bool, image string) sched.SandboxSpec {
		t.Helper()
		n++
		a := sandboxAdmission()
		a.SandboxID = fmt.Sprintf("33333333-2222-3333-4444-%012d", n)
		a.Docker, a.ImageKey = docker, image
		if err := runner.RunSandbox(t.Context(), a, nil, sched.SandboxHooks{}, make(chan sched.SandboxControl)); err != nil {
			t.Fatal(err)
		}
		return router.lastSpec()
	}
	captured := func(want int) capture {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for len(router.captures()) < want && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		got := router.captures()
		if len(got) != want {
			t.Fatalf("%d captures, want %d", len(got), want)
		}
		for ledger.ResidentFor(got[want-1].spec.Instance) && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		return got[want-1]
	}
	key := func(c capture) string { return "snap/" + c.namespace + "/captures/" + c.captureID + "/v2/mem" }
	restored := func(what string, s sched.SandboxSpec, want capture) {
		t.Helper()
		if s.Snapshot == nil || s.Snapshot.StorageKey != key(want) {
			t.Fatalf("%s restored %+v, want %s", what, s.Snapshot, key(want))
		}
	}

	// The first Docker session cold-boots and leaves the plain snapshot, which
	// every session of the machine can restore.
	if s := session(true, ""); s.Snapshot != nil || !s.Docker {
		t.Fatalf("the first session %+v", s)
	}
	plain := captured(1)
	first := session(true, "")
	restored("the next Docker session", first, plain)
	if !first.Docker {
		t.Fatal("the session lost Docker")
	}
	docker := captured(2)
	if !docker.spec.Docker || plain.spec.Docker || docker.captureID == plain.captureID {
		t.Fatalf("captures plain %+v docker %+v; want a Docker capture under keys of its own", plain, docker)
	}
	restored("a Docker session", session(true, ""), docker)
	restored("a plain session", session(false, ""), plain)

	// A Docker snapshot that fails to restore is dropped alone.
	router.mu.Lock()
	router.failRestore = true
	router.mu.Unlock()
	session(true, "")
	router.mu.Lock()
	router.failRestore = false
	router.mu.Unlock()
	docker = captured(3)
	restored("a Docker session after its shape was captured again", session(true, ""), docker)
	restored("a plain session after the Docker shape failed", session(false, ""), plain)

	// A template has one shape, with or without Docker.
	session(true, build1)
	template := captured(4)
	if template.spec.Docker {
		t.Fatal("a template was captured as a Docker shape")
	}
	restored("a template session", session(false, build1), template)
	restored("a template's Docker session", session(true, build1), template)
	captured(4)
}

// A plain snapshot that fails under a Docker session leaves the plain slot,
// not the empty Docker one, and the session's cold boot fills it again.
func TestSandboxDockerFallbackDropsThePlainSnapshot(t *testing.T) {
	runner, router, ledger := snapshotFixture(t, true)
	run := func(id string, docker bool) sched.SandboxSpec {
		t.Helper()
		a := sandboxAdmission()
		a.SandboxID, a.Docker = id, docker
		if err := runner.RunSandbox(t.Context(), a, nil, sched.SandboxHooks{}, make(chan sched.SandboxControl)); err != nil {
			t.Fatal(err)
		}
		return router.lastSpec()
	}
	wait := func(want int) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if got := router.captures(); len(got) == want && !ledger.ResidentFor(got[want-1].spec.Instance) {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("%d captures, want %d", len(router.captures()), want)
	}
	run("44444444-2222-3333-4444-000000000001", false)
	wait(1)
	router.mu.Lock()
	router.failRestore = true
	router.mu.Unlock()
	failed := run("44444444-2222-3333-4444-000000000002", true).Snapshot
	if failed == nil {
		t.Fatal("the Docker session was not offered the plain snapshot")
	}
	router.mu.Lock()
	router.failRestore = false
	router.mu.Unlock()
	wait(2)
	if s := run("44444444-2222-3333-4444-000000000003", false); s.Snapshot == nil || s.Snapshot == failed {
		t.Fatalf("a plain session was given %+v; want the new capture, not the one that failed", s.Snapshot)
	}
}

// A Docker capture that fails is not tried again by every session after it,
// and Docker sessions keep the plain snapshot.
func TestSandboxDockerCaptureFailureBacksOff(t *testing.T) {
	runner, router, ledger := snapshotFixture(t, true)
	router.failCapture = func(spec sched.SandboxSpec) bool { return spec.Docker }
	for i := range 5 {
		a := sandboxAdmission()
		a.SandboxID, a.Docker = fmt.Sprintf("55555555-2222-3333-4444-%012d", i), true
		if err := runner.RunSandbox(t.Context(), a, nil, sched.SandboxHooks{}, make(chan sched.SandboxControl)); err != nil {
			t.Fatal(err)
		}
		if s := router.lastSpec(); (s.Snapshot != nil) != (i > 0) {
			t.Fatalf("session %d was given %+v", i, s.Snapshot)
		}
		// A capture holds a reservation until its outcome is recorded: its
		// own beside a running session, or the session's after it.
		deadline := time.Now().Add(5 * time.Second)
		for ledger.ResidentRAM() > 0 {
			if time.Now().After(deadline) {
				t.Fatal("a reservation was not released")
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	if got := router.captures(); len(got) != 2 || got[0].spec.Docker || !got[1].spec.Docker {
		t.Fatalf("captures %+v; want the plain one and one failed Docker one", got)
	}
}

func TestSandboxDockerCaptureTimeout(t *testing.T) {
	plain, docker := sched.SandboxCaptureTimeout(sched.SandboxSpec{}), sched.SandboxCaptureTimeout(sched.SandboxSpec{Docker: true})
	// fcvm's bounds: 60 s for guest-init, 100 s for the browser's prewarm and
	// 70 s for Docker's, before the memory is written.
	if docker <= plain || docker < 230*time.Second+time.Minute {
		t.Fatalf("docker capture budget %s, plain %s", docker, plain)
	}
	if docker >= sched.SandboxSnapshotAbandoned {
		t.Fatalf("docker capture budget %s outlives the abandoned limit", docker)
	}
}
