// adr: 20261205174347 amendment 8 — the read-back starts only once the guest
// has taken much of its compressed memory back by itself.
package fcvm

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestGuestNeedsReadBack(t *testing.T) {
	const mb = 1 << 20
	for _, tc := range []struct {
		name string
		left []int64 // swapped memory at each check; the last one repeats
		err  error
		want bool
	}{
		{"a call that needs little", []int64{830 * mb, 790 * mb}, nil, false},
		{"a call that keeps going", []int64{830 * mb, 790 * mb, 750 * mb}, nil, true},
		{"little left to read", []int64{100 * mb}, nil, false},
		{"the VM is gone", []int64{0}, errors.New("no such file"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 20*readBackPollEvery)
			defer cancel()
			i := -1
			got := guestNeedsReadBack(ctx, 850*mb, func() (int64, error) {
				i = min(i+1, len(tc.left)-1)
				return tc.left[i], tc.err
			})
			if got != tc.want {
				t.Fatalf("read back = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestReadBackWorkers(t *testing.T) {
	for cpus, want := range map[int]int{1: 1, 4: 2, 16: 8, 64: 8} {
		if got := readBackWorkers(cpus); got != want {
			t.Errorf("%d CPUs: %d workers, want %d", cpus, got, want)
		}
	}
	if readBackTimeout < 10*readBackPollEvery || readBackTimeout > 10*time.Second {
		t.Errorf("read-back timeout %v", readBackTimeout)
	}
}
