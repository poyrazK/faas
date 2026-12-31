package vmmdgrpc

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// deadGuestVMM answers fs_usage with err, and records the VMs it was asked
// to end. freezeOnDial makes the VM read as frozen once it was dialed: a
// freeze that raced the reading.
type deadGuestVMM struct {
	VmmdAPI
	err          error
	freezeOnDial bool
	dialed       bool
	killed       []string
}

func (v *deadGuestVMM) SandboxPrivateBytes(string) (int64, error) { return 1, nil }
func (v *deadGuestVMM) QuietPauseReport(string) fcvm.QuietPauseReport {
	return fcvm.QuietPauseReport{}
}
func (v *deadGuestVMM) FrozenState(string) (bool, time.Time) {
	return v.freezeOnDial && v.dialed, time.Time{}
}
func (v *deadGuestVMM) SandboxFsUsage(context.Context, string, string) (sandboxproto.FsUsageResult, error) {
	v.dialed = true
	return sandboxproto.FsUsageResult{TotalBytes: 1 << 30}, v.err
}
func (v *deadGuestVMM) KillSandboxVM(instance string) bool {
	v.killed = append(v.killed, instance)
	return true
}

// A guest that stops answering can leave its VM process running. vmmd ends
// the VM once SandboxGuestProbeMisses readings in a row went unanswered
// over SandboxGuestDeadSec, and never for a guest it did not ask.
func TestSandboxDeadGuestEndsItsVM(t *testing.T) {
	wake := fcvm.SandboxWakeRequest{Instance: "vm-1", SandboxID: "sbx-1", VcpuCount: 1, MemSizeMiB: 512}
	unanswered := errors.New("dial sandbox session: no ack")
	t0 := time.Unix(1_800_000_000, 0)
	dead := time.Duration(api.SandboxGuestDeadSec) * time.Second
	run := func(kill bool, vmm *deadGuestVMM, at ...time.Duration) *deadGuestVMM {
		s := &Server{log: slog.New(slog.NewTextHandler(io.Discard, nil)), sandboxDeadGuestKill: kill}
		act, st := newSandboxActivity("sbx-1", api.PlanPro), newSandboxStats(1, 512, time.Second)
		for _, d := range at {
			s.readDisk(vmm, wake, act, st, t0.Add(d), time.Time{})
			act.lastCheck.Wait()
		}
		return vmm
	}
	misses := make([]time.Duration, 0, api.SandboxGuestProbeMisses+1)
	for i := range api.SandboxGuestProbeMisses {
		misses = append(misses, time.Duration(i)*time.Second)
	}

	if v := run(true, &deadGuestVMM{err: unanswered}, misses...); len(v.killed) != 0 {
		t.Fatalf("ended the VM after %d misses within %v, before %v passed", len(misses), misses[len(misses)-1], dead)
	}
	if v := run(true, &deadGuestVMM{err: unanswered}, 0, dead); len(v.killed) != 0 {
		t.Fatalf("ended the VM after 2 misses, want %d", api.SandboxGuestProbeMisses)
	}
	if v := run(true, &deadGuestVMM{err: unanswered}, append(misses, dead, dead+time.Second, 2*dead)...); len(v.killed) != 1 || v.killed[0] != "vm-1" {
		t.Fatalf("a dead guest's VM ended %v, want vm-1 once", v.killed)
	}
	if v := run(false, &deadGuestVMM{err: unanswered}, append(misses, dead)...); len(v.killed) != 0 {
		t.Fatal("ended the VM with the switch off")
	}
	// A freeze that raced the dial is no miss: the guest was not asked.
	if v := run(true, &deadGuestVMM{err: unanswered, freezeOnDial: true}, append(misses, dead)...); len(v.killed) != 0 {
		t.Fatal("ended a VM that froze during the reading")
	}
	// A guest-init from before fs_usage answers with a guest error: alive.
	if v := run(true, &deadGuestVMM{err: &sandboxproto.GuestError{Code: "unknown_op"}}, append(misses, dead)...); len(v.killed) != 0 {
		t.Fatal("ended a VM whose guest answered with an error")
	}
}

// An answer ends the run of misses: the count starts again.
func TestSandboxGuestAnswerClearsItsMisses(t *testing.T) {
	st := newSandboxStats(1, 512, time.Second)
	t0 := time.Unix(1_800_000_000, 0)
	dead := time.Duration(api.SandboxGuestDeadSec) * time.Second
	for i := range api.SandboxGuestProbeMisses - 1 {
		if _, _, d := st.guestMissed(t0.Add(time.Duration(i) * dead)); d {
			t.Fatalf("dead after %d misses", i+1)
		}
	}
	st.guestAnswered()
	if n, since, d := st.guestMissed(t0.Add(10 * dead)); d || n != 1 || !since.Equal(t0.Add(10*dead)) {
		t.Fatalf("after an answer: %d misses since %v, dead %v", n, since, d)
	}
}

// evidenceVMM is a deadGuestVMM whose VM the host can read, until gone.
type evidenceVMM struct {
	deadGuestVMM
	reads, goneAfter int
	killedAtRead     int
}

func (v *evidenceVMM) SandboxHostEvidence(string) (fcvm.VMHostEvidence, bool) {
	if v.goneAfter > 0 && v.reads == v.goneAfter {
		return fcvm.VMHostEvidence{}, false
	}
	v.reads++
	return fcvm.VMHostEvidence{Threads: []string{"firecracker state=D stack=balance_dirty_pages"}}, true
}

func (v *evidenceVMM) KillSandboxVM(string) bool {
	v.killedAtRead = v.reads
	return true
}

// vmmd logs the host's view of a silent guest's VM once, before it ends it.
func TestSandboxSilentGuestLogsHostEvidence(t *testing.T) {
	old := sandboxEvidenceEvery
	sandboxEvidenceEvery = time.Millisecond
	t.Cleanup(func() { sandboxEvidenceEvery = old })
	run := func(v *evidenceVMM, ended bool) string {
		var out bytes.Buffer
		v.err = errors.New("no ack")
		s := &Server{log: slog.New(slog.NewTextHandler(&out, nil)), sandboxDeadGuestKill: true}
		act, st := newSandboxActivity("sbx-1", api.PlanPro), newSandboxStats(1, 512, time.Second)
		if ended {
			close(act.done)
			sandboxEvidenceEvery = time.Minute
			defer func() { sandboxEvidenceEvery = time.Millisecond }()
		}
		t0 := time.Unix(1_800_000_000, 0)
		for i := range api.SandboxGuestProbeMisses + 3 {
			s.readDisk(v, fcvm.SandboxWakeRequest{Instance: "vm-1", SandboxID: "sbx-1"}, act, st,
				t0.Add(time.Duration(i)*api.SandboxGuestDeadSec*time.Second), time.Time{})
			act.lastCheck.Wait()
		}
		return out.String()
	}
	v := &evidenceVMM{}
	out := run(v, false)
	if n := strings.Count(out, "silent guest, host view"); n != sandboxEvidenceReadings || !strings.Contains(out, "balance_dirty_pages") {
		t.Fatalf("logged %d readings, want %d with the stack:\n%s", n, sandboxEvidenceReadings, out)
	}
	if v.killedAtRead != sandboxEvidenceReadings {
		t.Fatalf("ended the VM after %d readings, want %d: the evidence goes with the VM", v.killedAtRead, sandboxEvidenceReadings)
	}
	if v := (&evidenceVMM{goneAfter: 1}); strings.Count(run(v, false), "host view") != 1 {
		t.Fatal("kept reading a VM that was gone")
	}
	if v := (&evidenceVMM{}); strings.Count(run(v, true), "host view") != 1 {
		t.Fatal("waited for more readings of a session that ended")
	}
}

// lateVMM is a deadGuestVMM asked one last time: ask is what the guest does.
type lateVMM struct {
	deadGuestVMM
	ask    func(ctx context.Context) error
	asked  int
	paused atomic.Bool
}

func (v *lateVMM) SandboxGuestAnswers(ctx context.Context, _, _ string) error {
	v.asked++
	return v.ask(ctx)
}

func (v *lateVMM) QuietPauseReport(string) fcvm.QuietPauseReport {
	return fcvm.QuietPauseReport{Paused: v.paused.Load()}
}

// silence reads a session's disk until vmmd takes its guest for dead, which
// starts the last check, and returns the session's state.
func silence(v *lateVMM) (*sandboxActivity, *sandboxStats) {
	v.err = errors.New("no ack")
	s := &Server{log: slog.New(slog.NewTextHandler(io.Discard, nil)), sandboxDeadGuestKill: true}
	act, st := newSandboxActivity("sbx-1", api.PlanPro), newSandboxStats(1, 512, time.Second)
	for i := range api.SandboxGuestProbeMisses {
		s.readDisk(v, fcvm.SandboxWakeRequest{Instance: "vm-1", SandboxID: "sbx-1"}, act, st,
			time.Unix(1_800_000_000, 0).Add(time.Duration(i)*api.SandboxGuestDeadSec*time.Second), time.Time{})
	}
	return act, st
}

func fastLastCheck(t *testing.T) {
	t.Helper()
	oldPoll := sandboxLastCheckPoll
	sandboxLastCheckPoll = time.Millisecond
	t.Cleanup(func() { sandboxLastCheckPoll = oldPoll })
}

// A guest that is only overloaded misses the short readings but answers the
// last check: its VM stays, and its misses start again.
func TestSandboxLastCheckSparesALiveGuest(t *testing.T) {
	fastLastCheck(t)
	alive := &lateVMM{ask: func(context.Context) error { return nil }}
	act, st := silence(alive)
	act.lastCheck.Wait()
	if alive.asked != 1 || len(alive.killed) != 0 || st.guestSilent() || st.misses != 0 {
		t.Fatalf("a live guest: asked %d times, ended %v, %d misses", alive.asked, alive.killed, st.misses)
	}
	dead := &lateVMM{ask: func(context.Context) error { return errors.New("no ack") }}
	act, _ = silence(dead)
	act.lastCheck.Wait()
	if len(dead.killed) != 1 {
		t.Fatalf("a dead guest's VM ended %v, want once", dead.killed)
	}
	// A disk reading it answers meanwhile counts too.
	late := &lateVMM{}
	reading, answered := make(chan struct{}), make(chan struct{})
	late.ask = func(context.Context) error {
		close(reading)
		<-answered
		return errors.New("no ack")
	}
	act, st = silence(late)
	<-reading
	st.guestAnswered()
	close(answered)
	act.lastCheck.Wait()
	if len(late.killed) != 0 {
		t.Fatal("ended the VM of a guest that answered a reading")
	}
}

// Time the VM is paused is no time the guest was asked: the check goes on
// once it is awake, and its verdict is about that time alone.
func TestSandboxLastCheckCountsOnlyAwakeTime(t *testing.T) {
	fastLastCheck(t)
	run := func(afterPause error) *lateVMM {
		v := &lateVMM{}
		v.ask = func(ctx context.Context) error {
			if v.asked > 1 {
				return afterPause
			}
			v.paused.Store(true)
			time.AfterFunc(50*time.Millisecond, func() { v.paused.Store(false) })
			select {
			case <-ctx.Done():
			case <-time.After(10 * time.Second):
				t.Error("kept asking a paused guest")
			}
			return errors.New("no ack")
		}
		act, _ := silence(v)
		act.lastCheck.Wait()
		return v
	}
	if v := run(nil); v.asked != 2 || len(v.killed) != 0 {
		t.Fatalf("a live guest paused meanwhile: asked %d times, ended %v, want 2 and none", v.asked, v.killed)
	}
	if v := run(errors.New("no ack")); v.asked != 2 || len(v.killed) != 1 {
		t.Fatalf("a dead guest paused meanwhile: asked %d times, ended %v, want 2 and once", v.asked, v.killed)
	}
}

// The last check holds up neither a pause nor the sampler, and gives way to
// a pause or the session's end.
func TestSandboxLastCheckGivesWay(t *testing.T) {
	fastLastCheck(t)
	for name, leave := range map[string]func(*sandboxActivity) bool{
		"pause": func(act *sandboxActivity) bool { return act.beginPause() },
		"cutting pause": func(act *sandboxActivity) bool {
			return act.beginCuttingPause(context.Background(), time.Second)
		},
		"end": func(act *sandboxActivity) bool { act.gone.Store(true); close(act.done); return true },
	} {
		v := &lateVMM{}
		asking := make(chan struct{})
		v.ask = func(ctx context.Context) error {
			close(asking)
			select {
			case <-ctx.Done():
			case <-time.After(10 * time.Second):
				t.Errorf("%s: the last check went on", name)
			}
			return errors.New("no ack")
		}
		act, st := silence(v) // Returns while the check runs.
		<-asking
		if !leave(act) {
			t.Fatalf("%s: refused during the last check", name)
		}
		act.lastCheck.Wait()
		if len(v.killed) != 0 || st.guestSilent() {
			t.Fatalf("%s: ended %v, silent %v, want neither", name, v.killed, st.guestSilent())
		}
	}
}

// A pause that begins as the last check runs out keeps the VM. When that
// pause fails, a hung guest is still found dead and its VM ended.
func TestSandboxLastCheckAfterAFailedPause(t *testing.T) {
	v := &lateVMM{}
	v.err = errors.New("no ack")
	s := &Server{log: slog.New(slog.NewTextHandler(io.Discard, nil)), sandboxDeadGuestKill: true}
	act, st := newSandboxActivity("sbx-1", api.PlanPro), newSandboxStats(1, 512, time.Second)
	var read chan struct{} // Closed once the reading let go of its hold, which refuses a pause.
	v.ask = func(context.Context) error {
		<-read
		if v.asked == 1 && !act.beginPause() {
			t.Error("the pause was refused")
		}
		return errors.New("no ack")
	}
	reads := 0
	silence := func() {
		for range api.SandboxGuestProbeMisses {
			read = make(chan struct{})
			s.readDisk(v, fcvm.SandboxWakeRequest{Instance: "vm-1", SandboxID: "sbx-1"}, act, st,
				time.Unix(1_800_000_000, 0).Add(time.Duration(reads)*api.SandboxGuestDeadSec*time.Second), time.Time{})
			close(read)
			act.lastCheck.Wait()
			reads++
		}
	}
	silence()
	if v.asked != 1 || len(v.killed) != 0 {
		t.Fatalf("while pausing: asked %d times, ended %v, want 1 and none", v.asked, v.killed)
	}
	act.endPause()
	silence()
	if v.asked != 2 || len(v.killed) != 1 {
		t.Fatalf("after the failed pause: asked %d times, ended %v, want 2 and once", v.asked, v.killed)
	}
}
