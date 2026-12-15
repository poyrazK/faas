//go:build linux || darwin

// adr: 568 — measure the locked journal checks up to the native FD handoff.
package fcvm

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

// Stop at the first kernel setup operation. The launch still takes the VM
// lock, reads the real journals and verifies the fixture's mount and groups.
type stopAtDevicePrepare struct {
	nativeJailDeviceBackend
	stop error
}

func (s stopAtDevicePrepare) Prepare(context.Context, nativeLaunchRecord, string, nativeTunSource) (nativeJailDeviceInputs, error) {
	return nil, s.stop
}

func BenchmarkNativeJailDeviceChecks(b *testing.B) {
	for _, tc := range []struct{ bindings, helpers int }{{1, 0}, {16, 4}} {
		b.Run(fmt.Sprintf("bindings=%d/helpers=%d", tc.bindings, tc.helpers), func(b *testing.B) {
			j, owner, _, _ := nativeJailDeviceFixture(b)
			tun := nativeTunBindJournal{owner: j.owner}
			records, err := tun.records()
			if err != nil || len(records) != 1 {
				b.Fatalf("staged bindings = %d, err = %v", len(records), err)
			}
			for i := 1; i < tc.bindings; i++ {
				other := records[0]
				other.Owner.Generation = uuid.NewString()
				other.Removed = true
				if err := tun.write(other); err != nil {
					b.Fatal(err)
				}
			}
			if tc.helpers > 0 {
				if err := os.MkdirAll(j.root(owner.Generation), 0o700); err != nil {
					b.Fatal(err)
				}
			}
			for range tc.helpers {
				retired := nativeLaunchRecord{Version: 1, Generation: uuid.NewString(), KernelBootID: owner.KernelBootID,
					Lease: owner.Lease, Revoked: true, ExitConfirmed: true, ResourcesRemoved: true}
				group, err := j.groups.Plan(retired.Generation)
				if err != nil {
					b.Fatal(err)
				}
				if err := j.write(owner, nativeHostHelperRecord{OwnerGeneration: owner.Generation, Group: group, Launch: retired, Purpose: nativeHostHelperEffect}); err != nil {
					b.Fatal(err)
				}
			}
			stop := errors.New("reached device preparation")
			j.owner.jailDevices = stopAtDevicePrepare{j.owner.jailDevices, stop}
			helper, err := os.Executable()
			if err != nil {
				b.Fatal(err)
			}
			cmd, err := newNativeJailDeviceCommand(helper)
			if err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			for b.Loop() {
				if _, started, err := j.launch(b.Context(), owner, cmd); started || !errors.Is(err, stop) {
					b.Fatalf("started = %v, err = %v", started, err)
				}
			}
		})
	}
}

func TestNativeJailDeviceLaunchChecksFreshAuthority(t *testing.T) {
	for _, tc := range []struct{ change, want string }{
		{"wrong root", "original root differs"},
		{"missing", "binding is absent"},
		{"different generation", "binding is absent"},
		{"retired", "no required preparation"},
		{"changed mount", "original mount changed"},
		{"corrupt peer", "unexpected ownership entry"},
	} {
		t.Run(tc.change, func(t *testing.T) {
			j, owner, backend, _ := nativeJailDeviceFixture(t)
			tun := nativeTunBindJournal{owner: j.owner, backend: j.owner.tunBinds}
			record := mustNativeTunRecords(t, &tun)[0]
			// A previous successful inspection cannot authorize another launch.
			if err := tun.require(owner, false); err != nil {
				t.Fatal(err)
			}
			switch tc.change {
			case "wrong root":
				j.deviceRoot += "-other"
			case "missing", "different generation":
				if err := os.Remove(tun.path(record)); err != nil {
					t.Fatal(err)
				}
				if tc.change == "different generation" {
					record.Owner.Generation = uuid.NewString()
					if err := tun.write(record); err != nil {
						t.Fatal(err)
					}
				}
			case "retired":
				record.Removed = true
				if err := tun.write(record); err != nil {
					t.Fatal(err)
				}
			case "changed mount":
				delete(tun.backend.(*nativeTunBackendFixture).mounts, record.Root)
			case "corrupt peer":
				if err := os.WriteFile(filepath.Join(tun.root(), "zz-untrusted"), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			cmd, _ := nativeJailFixtureCommand(t)
			_, started, err := j.launch(t.Context(), owner, cmd)
			if started || err == nil || !strings.Contains(err.Error(), tc.want) || backend.prepares != 0 {
				t.Fatalf("started=%v prepares=%d err=%v, want rejection before preparation (%s)", started, backend.prepares, err, tc.want)
			}
		})
	}
}

func TestNativeJailDeviceTimingBreakdown(t *testing.T) {
	start := time.Unix(1000, 0)
	at := func(us int) time.Time { return start.Add(time.Duration(us) * time.Microsecond) }
	capture := nativeDeviceTimings{
		prepareStart: at(1000), waitMntns: time.Millisecond, waitChroot: 2 * time.Millisecond,
		startCall: at(4500), startDone: at(5250), gateReleased: at(6250),
		waitDone: at(7750), receiptStart: at(9750),
	}
	timing := capture.partition(at(125), at(11000))
	want := nativeSetupTimes{
		Prepare: 500 * time.Microsecond, Start: 750 * time.Microsecond, Gate: time.Millisecond,
		Wait: 1500 * time.Microsecond, Retire: 2 * time.Millisecond, Receipt: 1250 * time.Microsecond,
	}
	if timing.NativeSetup != want || timing.SetupJailMs != 7 || timing.JournalChecks != 875*time.Microsecond || timing.WaitMntnsMs != 1 || timing.WaitChrootMs != 2 {
		t.Fatalf("native device phases = %+v, want setup %+v with separate journal and jailer waits", timing, want)
	}
	capture.receiptStart = time.Time{}
	if got := capture.partition(start, at(9750)); got.NativeSetup != (nativeSetupTimes{}) {
		t.Fatalf("partial handoff reported completed phases: %+v", got)
	}
}
