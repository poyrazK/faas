//go:build linux

package main

import (
	"context"
	"encoding/json"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/dbguest"
)

func (g *databaseGuest) collectSessions(database string, pid int32, response dbguest.Response) dbguest.Response {
	if response.State != dbguest.StateReady || !g.diagnosticsRunning.CompareAndSwap(false, true) {
		response.Error = dbguest.ErrCodeNotReady
		return response
	}
	defer g.diagnosticsRunning.Store(false)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	sql, variable := dbguest.SessionSQL, ""
	if pid > 0 {
		sql, variable = dbguest.TargetSessionSQL, "session_pid="+strconv.FormatInt(int64(pid), 10)
	}
	data, err := g.queryInWithVariable(ctx, database, sql, variable)
	var sample dbguest.SessionSample
	if err != nil || json.Unmarshal([]byte(data), &sample) != nil || sample.SampledAt.IsZero() || sample.Sessions == nil ||
		(pid > 0 && !sample.MatchesPID(pid)) {
		response.Error = dbguest.ErrCodeNotReady
		return response
	}
	if len(sample.Sessions) > dbguest.MaxSessionRows {
		sample.Sessions = sample.Sessions[:dbguest.MaxSessionRows]
		sample.HasMore = true
	}
	response.Sessions = &sample
	return response
}
