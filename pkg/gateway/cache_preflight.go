package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/deploymentcheck"
	"github.com/onebox-faas/faas/pkg/reqbudget"
	"github.com/onebox-faas/faas/pkg/state"
)

// InspectCandidateCacheRoute runs the publication predicate against one
// already-validated running replica. It never invokes wake or cache writes.
// Only a verdict and an HTTP status leave the gateway.
func (h *Handler) InspectCandidateCacheRoute(ctx context.Context, app App, target Target, host, path, ruleID string) api.DeploymentCachePreflightRoute {
	row, _ := h.captureCandidateCacheRoute(ctx, app, target, host, path, ruleID)
	return row
}

func (h *Handler) PrepareCandidateCacheRoutes(ctx context.Context, app App, target Target, input deploymentcheck.CachePreflightTarget) ([]api.DeploymentCachePreflightRoute, []byte, time.Time, error) {
	rows := make([]api.DeploymentCachePreflightRoute, 0, len(input.Routes))
	records := make([]redisResponseCacheRecord, 0, len(input.Routes))
	deadline := time.Now().Add(api.CachePreparationMaxAge)
	for _, route := range input.Routes {
		row, record := h.captureCandidateCacheRoute(ctx, app, target, input.Host, route.Path, route.RuleID)
		rows = append(rows, row)
		if row.Result == api.CachePreflightEligible {
			records = append(records, record)
			if record.FreshUntil.Before(deadline) {
				deadline = record.FreshUntil
			}
		}
	}
	if len(records) != len(rows) {
		return rows, nil, time.Time{}, nil
	}
	batch := state.CachePublicationBatch{}
	for i, record := range records {
		record.Version = redisPreparedResponseCacheVersion
		record.ProductionHost = input.Host
		record.FreshUntil, record.RevalidateUntil, record.ErrorUntil = deadline, deadline, deadline
		payload, err := json.Marshal(record)
		if err != nil {
			return rows, nil, time.Time{}, fmt.Errorf("encode prepared cache response: %w", err)
		}
		if len(payload) > state.ResponseCachePublicationMaxPayloadBytes {
			rows[i].Result, rows[i].Reason = api.CachePreflightNeedsAttention, "response_too_large"
			return rows, nil, time.Time{}, nil
		}
		if len(records) == 1 {
			return rows, payload, deadline, nil
		}
		batch.Members = append(batch.Members, state.CachePublicationBatchMember{Path: rows[i].Path, Response: payload})
	}
	payload, err := json.Marshal(batch)
	return rows, payload, deadline, err
}

func (h *Handler) captureCandidateCacheRoute(ctx context.Context, app App, target Target, host, path, ruleID string) (api.DeploymentCachePreflightRoute, redisResponseCacheRecord) {
	row := api.DeploymentCachePreflightRoute{Path: path, Result: api.CachePreflightNeedsAttention, Reason: "response_unavailable"}
	if target.AppID != app.ID || target.DeploymentID == "" || target.InstanceID == "" {
		return row, redisResponseCacheRecord{}
	}
	ctx, cancel := context.WithTimeout(reqbudget.WithoutBudget(ctx), api.CachePreflightRouteTimeout)
	defer cancel()
	req := cachePublicationGET(ctx, host, path)
	if req == nil {
		return row, redisResponseCacheRecord{}
	}
	rule := h.cachePublicationRule(WithEdgeRuleScope(ctx, app), host, path, ruleID)
	if rule == nil {
		row.Reason = "rule_changed"
		return row, redisResponseCacheRecord{}
	}
	capture := h.captureCacheResponse(ctx, req, app, rule, target, state.ResponseCachePublicationMaxBytes, true)
	if capture == nil || !capture.headerOK {
		return row, redisResponseCacheRecord{}
	}
	row.HTTPStatus = capture.status
	if capture.status != http.StatusOK {
		row.Reason = "unexpected_status"
		return row, redisResponseCacheRecord{}
	}
	if row.Reason = capture.storeDenial(); row.Reason != "" {
		return row, redisResponseCacheRecord{}
	}
	key := responseCacheKeyForRequest(req, app.ID, target.DeploymentID, rule)
	record := cachePublicationRecord(capture, key, rule, time.Now())
	record.StoredAt = time.Now()
	payload, err := json.Marshal(record)
	if err != nil || len(payload) > state.ResponseCachePublicationMaxPayloadBytes {
		row.Reason = "response_too_large"
		return row, redisResponseCacheRecord{}
	}
	row.Result = api.CachePreflightEligible
	return row, record
}
