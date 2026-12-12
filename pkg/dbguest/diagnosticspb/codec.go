package diagnosticspb

import (
	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/dbguest"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func Encode(s *dbguest.ActivitySample) *vmmdpb.DatabaseActivitySample {
	if s == nil {
		return nil
	}
	out := &vmmdpb.DatabaseActivitySample{
		SampledAt: timestamppb.New(s.SampledAt), Connections: s.Connections, ConnectionLimit: s.ConnectionLimit,
		ActiveTransactions: s.ActiveTransactions, OldestActiveTransactionMs: s.OldestActiveTransactionMS,
		IdleInTransaction: s.IdleInTransaction, OldestIdleTransactionMs: s.OldestIdleTransactionMS, LockWaits: s.LockWaits,
	}
	for _, wait := range s.BlockedSessions {
		out.BlockedSessions = append(out.BlockedSessions, &vmmdpb.DatabaseActivitySample_BlockedSession{
			Pid: wait.PID, BlockingPids: wait.BlockingPIDs,
		})
	}
	for _, blocker := range s.BlockerSessions {
		out.BlockerSessions = append(out.BlockerSessions, &vmmdpb.DatabaseActivitySample_BlockerSession{
			Pid: blocker.PID, State: blocker.State, TransactionAgeMs: blocker.TransactionAgeMS,
			WaitingOnLock: blocker.WaitingOnLock, ApplicationName: blocker.ApplicationName,
			WaitEventType: blocker.WaitEventType, WaitEvent: blocker.WaitEvent,
			BackendStart: encodeBackendStart(blocker.BackendStart),
		})
	}
	return out
}

func Decode(s *vmmdpb.DatabaseActivitySample) *dbguest.ActivitySample {
	if s == nil || s.GetSampledAt().CheckValid() != nil || s.GetConnectionLimit() <= 0 {
		return nil
	}
	out := &dbguest.ActivitySample{
		SampledAt: s.GetSampledAt().AsTime(), Connections: s.GetConnections(), ConnectionLimit: s.GetConnectionLimit(),
		ActiveTransactions: s.GetActiveTransactions(), OldestActiveTransactionMS: s.GetOldestActiveTransactionMs(),
		IdleInTransaction: s.GetIdleInTransaction(), OldestIdleTransactionMS: s.GetOldestIdleTransactionMs(), LockWaits: s.GetLockWaits(),
		BlockedSessions: make([]dbguest.LockWait, 0, len(s.GetBlockedSessions())),
	}
	for _, wait := range s.GetBlockedSessions() {
		pids := append([]int32{}, wait.GetBlockingPids()...)
		out.BlockedSessions = append(out.BlockedSessions, dbguest.LockWait{PID: wait.GetPid(), BlockingPIDs: pids})
	}
	for _, blocker := range s.GetBlockerSessions() {
		if blocker.GetPid() <= 0 {
			continue
		}
		out.BlockerSessions = append(out.BlockerSessions, dbguest.LockBlockerSession{
			PID: blocker.GetPid(), State: blocker.GetState(), TransactionAgeMS: blocker.TransactionAgeMs,
			WaitingOnLock: blocker.GetWaitingOnLock(), ApplicationName: blocker.GetApplicationName(),
			WaitEventType: blocker.GetWaitEventType(), WaitEvent: blocker.GetWaitEvent(),
			BackendStart: decodeBackendStart(blocker.GetBackendStart()),
		})
	}
	return out
}
