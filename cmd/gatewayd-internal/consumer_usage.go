package main

import (
	"context"
	"crypto/tls"
	"fmt"
	"log/slog"
	"time"

	apidpb "github.com/onebox-faas/faas/api/proto/onebox/faas/apid/v1"
	"github.com/onebox-faas/faas/pkg/apidgrpc"
	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/usageoutbox"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// confirmConsumerUsageReceiver fences a gateway upgrade against an older apid
// that would ignore usage_outboxed on collapsed debugger rows and double count.
// The deliberately malformed probe must be rejected before any database write.
func confirmConsumerUsageReceiver(ctx context.Context, target string, tlsCfg *tls.Config) error {
	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	client, err := apidgrpc.DialRequestTelemetry(probeCtx, target, tlsCfg)
	if err != nil {
		return err
	}
	defer func() { _ = client.Close() }()
	_, err = client.RecordConsumerUsage(probeCtx, &apidpb.ConsumerUsageEvent{})
	if status.Code(err) == codes.InvalidArgument {
		return nil
	}
	if err == nil {
		return fmt.Errorf("consumer usage receiver accepted invalid probe")
	}
	return fmt.Errorf("consumer usage receiver is not compatible: %w", err)
}

// deliverConsumerUsage never removes an event on timeout, DB error, lost
// acknowledgement, or an older apid without the RPC. Event IDs make replay
// safe after either process restarts.
func deliverConsumerUsage(ctx context.Context, q *usageoutbox.Outbox, target string, tlsCfg *tls.Config, log *slog.Logger, metrics *gateway.Metrics) {
	var client *apidgrpc.RequestTelemetryClientImpl
	defer func() {
		if client != nil {
			_ = client.Close()
		}
	}()
	var failures int
	for ctx.Err() == nil {
		item, ok, err := q.Next()
		if err == nil && !ok {
			select {
			case <-ctx.Done():
				return
			case <-time.After(250 * time.Millisecond):
				continue
			}
		}
		if err == nil {
			if client == nil {
				client, err = apidgrpc.DialRequestTelemetry(ctx, target, tlsCfg)
			}
			if err == nil {
				event := item.Event
				var audit *apidpb.RequestAuditEvidence
				if event.Audit != nil {
					audit = &apidpb.RequestAuditEvidence{
						RouteTemplate: event.Audit.RouteTemplate, Method: event.Audit.Method,
						HttpStatus: int32(event.Audit.HTTPStatus), LatencyMs: int32(event.Audit.LatencyMS),
						TraceId: event.Audit.TraceID, DeploymentId: event.Audit.DeploymentID,
						CommitSha: event.Audit.CommitSHA, OccurredAtUnixMs: event.Audit.OccurredAt.UnixMilli(),
						RequestId: event.Audit.RequestID,
						SourceIp:  event.Audit.SourceIP,
					}
				}
				callCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
				var receipt *apidpb.ConsumerUsageReceipt
				receipt, err = client.RecordConsumerUsage(callCtx, &apidpb.ConsumerUsageEvent{
					EventId: event.EventID, AccountId: event.AccountID, AppId: event.AppID,
					ConsumerId: event.ConsumerID, PlatformTenantId: event.PlatformTenantID,
					PlatformTenantSurfaceId:              event.PlatformTenantSurfaceID,
					PlatformTenantJwtAuthorizationRuleId: event.PlatformTenantJWTAuthorizationRuleID,
					WindowStartUnixMs:                    event.WindowStart.UnixMilli(), RequestCount: event.RequestCount,
					ErrorCount: event.ErrorCount, BillableUnits: event.BillableUnits,
					Audit:                  audit,
					DiscoveredRoute:        event.DiscoveredRoute,
					DiscoveredAtUnixMs:     event.DiscoveredAtUnixMs,
					DiscoveredDeploymentId: event.DiscoveredDeploymentID,
					BillingRoute:           event.BillingRoute,
					ComputeMs:              event.ComputeMS,
					UnbilledComputeMs:      event.UnbilledComputeMS,
					MeterUnits:             event.MeterUnits,
					ResponseBytes:          event.ResponseBytes,
					StatusOutcome:          event.StatusOutcome,
					LatencyMs:              int32(min(event.LatencyMS, 86_400_000)),
					SubjectHash:            event.SubjectHash,
					MemberId:               event.MemberID,
				})
				cancel()
				if err == nil && receipt == nil {
					err = fmt.Errorf("empty usage acknowledgement")
				}
				if err == nil && event.PlatformTenantSurfaceID != "" && !receipt.GetSurfaceAttributionSupported() {
					err = fmt.Errorf("apid does not acknowledge tenant-surface attribution")
				}
				if err == nil && event.PlatformTenantJWTAuthorizationRuleID != "" && !receipt.GetJwtTenantAttributionSupported() {
					err = fmt.Errorf("apid does not acknowledge JWT tenant attribution")
				}
				if err == nil && audit != nil && !receipt.GetAuditRecorded() {
					err = fmt.Errorf("request audit evidence not acknowledged by receiver")
				}
				if err == nil && event.DiscoveredRoute != "" && !receipt.GetDiscoveryRecorded() {
					err = fmt.Errorf("discovered route not acknowledged by receiver")
				}
				if err == nil && len(event.MeterUnits) > 0 && !receipt.GetMeterUsageRecorded() {
					err = fmt.Errorf("app-reported units not acknowledged by receiver")
				}
				if err == nil && (event.ComputeMS > 0 || event.ResponseBytes > 0) && !receipt.GetResourceUsageRecorded() {
					err = fmt.Errorf("compute and response size not acknowledged by receiver")
				}
				if err == nil {
					err = q.Ack(item)
				}
			}
		}
		if err == nil {
			metrics.IncUsageDelivered()
			failures = 0
			continue
		}
		// A permanent rejection never succeeds on retry: retrying it held
		// every later event from this node and, once the outbox filled,
		// withheld every billable response (bug hunt 2026-10-28 H38).
		if status.Code(err) == codes.InvalidArgument && ok {
			if qerr := q.Quarantine(item, err.Error()); qerr == nil {
				metrics.IncUsageQuarantined()
				log.Error("consumer usage event rejected by apid; quarantined", "event_id", item.Event.EventID, "err", err)
				failures = 0
				continue
			}
		}
		if client != nil {
			_ = client.Close()
			client = nil
		}
		metrics.IncUsageDeliveryFailure()
		failures++
		if failures == 1 || failures%12 == 0 {
			log.Warn("consumer usage delivery blocked; retaining event for replay", "err", err, "pending", q.Stats().PendingRecords)
		}
		backoff := time.Duration(failures) * time.Second
		if backoff > 30*time.Second {
			backoff = 30 * time.Second
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
	}
}

// monitorConsumerUsage drains the gateway from rotation before the bounded
// outbox fills. Existing in-flight responses can still race a disk failure;
// failures are counted and never misreported as delivered.
func monitorConsumerUsage(ctx context.Context, q *usageoutbox.Outbox, signal *gateway.ReadySignal, metrics *gateway.Metrics) {
	update := func() {
		stats := q.Stats()
		metrics.SetUsageOutboxPending(stats.PendingRecords, stats.PendingBytes)
		if err := q.Health(); err != nil {
			signal.Set(false, "consumer usage outbox unhealthy")
			return
		}
		if stats.PendingBytes >= stats.CapacityBytes*9/10 {
			signal.Set(false, "consumer usage outbox nearing capacity")
			return
		}
		signal.Set(true, "")
	}
	update()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			update()
		}
	}
}
