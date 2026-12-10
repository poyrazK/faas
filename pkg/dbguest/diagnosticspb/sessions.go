package diagnosticspb

import (
	"time"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/dbguest"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func EncodeSessions(s *dbguest.SessionSample) *vmmdpb.DatabaseSessionSample {
	if s == nil {
		return nil
	}
	out := &vmmdpb.DatabaseSessionSample{SampledAt: timestamppb.New(s.SampledAt), HasMore: s.HasMore, SelectedPid: s.SelectedPID}
	for _, row := range s.Sessions {
		out.Sessions = append(out.Sessions, &vmmdpb.DatabaseSessionSample_Session{
			Pid: row.PID, State: row.State, TransactionAgeMs: row.TransactionAgeMS, WaitEventType: row.WaitEventType,
			WaitEvent: row.WaitEvent, ApplicationName: row.ApplicationName, TargetId: row.TargetID, BackendStart: encodeBackendStart(row.BackendStart),
		})
	}
	return out
}

func DecodeSessions(s *vmmdpb.DatabaseSessionSample) *dbguest.SessionSample {
	if s.GetSampledAt().CheckValid() != nil || len(s.GetSessions()) > dbguest.MaxSessionRows {
		return nil
	}
	out := &dbguest.SessionSample{
		SampledAt: s.GetSampledAt().AsTime(), HasMore: s.GetHasMore(), SelectedPID: s.GetSelectedPid(),
		Sessions: make([]dbguest.SessionRow, 0, len(s.GetSessions())),
	}
	for _, row := range s.GetSessions() {
		if row.GetPid() <= 0 || row.GetTransactionAgeMs() < 0 {
			return nil
		}
		out.Sessions = append(out.Sessions, dbguest.SessionRow{
			PID: row.GetPid(), State: row.GetState(), TransactionAgeMS: row.GetTransactionAgeMs(), WaitEventType: row.GetWaitEventType(),
			WaitEvent: row.GetWaitEvent(), ApplicationName: row.GetApplicationName(), TargetID: row.GetTargetId(),
			BackendStart: decodeBackendStart(row.GetBackendStart()),
		})
	}
	return out
}

func encodeBackendStart(at *time.Time) *timestamppb.Timestamp {
	if at == nil || at.IsZero() {
		return nil
	}
	return timestamppb.New(*at)
}

func decodeBackendStart(at *timestamppb.Timestamp) *time.Time {
	if at == nil || !at.IsValid() {
		return nil
	}
	t := at.AsTime()
	if t.IsZero() {
		return nil
	}
	return &t
}
