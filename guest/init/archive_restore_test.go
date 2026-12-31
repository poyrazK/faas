package main

import (
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/dbarchive"
)

func TestFetchForRestoreTellsAnOutageFromTheEnd(t *testing.T) {
	outage := errors.New("dbarchive: internal")
	for _, tc := range []struct {
		name string
		errs []error // one per try; the last repeats
		want int
	}{
		{"found", []error{nil}, 0},
		{"end of the archive", []error{dbarchive.ErrNotFound}, 1},
		{"found after an outage", []error{outage, outage, nil}, 0},
		{"end after an outage", []error{outage, dbarchive.ErrNotFound}, 1},
		{"long outage", []error{outage}, archiveUnavailableExit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tries, reports := 0, 0
			var slept time.Duration
			got := fetchForRestore(func() error {
				err := tc.errs[min(tries, len(tc.errs)-1)]
				tries++
				return err
			}, archiveUnavailableWait, func(d time.Duration) { slept += d }, func(error) { reports++ })
			if got != tc.want || slept > archiveUnavailableWait || (tc.want == archiveUnavailableExit) != (slept == archiveUnavailableWait) {
				t.Fatalf("exit %d after %d tries and %v, want %d", got, tries, slept, tc.want)
			}
		})
	}
	if archiveUnavailableExit <= 125 {
		t.Fatal("PostgreSQL takes exit codes up to 125 as a missing file")
	}
}
