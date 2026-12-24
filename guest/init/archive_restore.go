package main

import (
	"errors"
	"time"

	"github.com/onebox-faas/faas/pkg/dbarchive"
)

const (
	// archiveUnavailableExit aborts recovery: PostgreSQL takes a
	// restore_command's exit code up to 125 as "no such file", which ends a
	// restore there and promotes it without the rest of its data.
	archiveUnavailableExit = 255
	// archiveUnavailableWait outlasts a short outage of the bucket or of
	// the node's dbbackupd.
	archiveUnavailableWait = 10 * time.Minute
	archiveRetryMax        = 15 * time.Second
	// archiveUnavailableMarker is left when a recovery was aborted for it.
	archiveUnavailableMarker = databaseSocketDir + "/archive-unavailable"
)

// fetchForRestore runs get until it succeeds (0), the archive answers that
// it has no such file (1), or budget has passed (archiveUnavailableExit).
func fetchForRestore(get func() error, budget time.Duration, sleep func(time.Duration), report func(error)) int {
	wait := time.Second
	for {
		err := get()
		if err == nil {
			return 0
		}
		if errors.Is(err, dbarchive.ErrNotFound) {
			return 1
		}
		report(err)
		if budget <= 0 {
			return archiveUnavailableExit
		}
		wait = min(wait, budget)
		sleep(wait)
		budget -= wait
		wait = min(wait*2, archiveRetryMax)
	}
}
