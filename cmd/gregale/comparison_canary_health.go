package main

import (
	"fmt"
	"io"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

func printComparisonCanaryHealth(w io.Writer, health *api.ComparisonCanaryHealth) {
	if health == nil {
		return
	}
	if rule := health.HoldRule; rule != "" {
		_, _ = fmt.Fprintf(w, "Canary hold %s\n", strings.ReplaceAll(strings.TrimPrefix(rule, "hold_"), "_", " "))
	}
	observation := health.Observation
	if observation == nil {
		_, _ = fmt.Fprintf(w, "Canary health evidence %s · no recorded observation\n", health.Status)
		return
	}
	_, _ = fmt.Fprintf(w, "Canary health evidence %s · step %d · %s to %s\n", health.Status, observation.Step+1, observation.WindowStart, observation.WindowEnd)
	if observation.Rule != health.HoldRule {
		_, _ = fmt.Fprintf(w, "  Recorded decision %s\n", strings.ReplaceAll(observation.Rule, "_", " "))
	}
	_, _ = fmt.Fprintf(w, "  Traffic configured %d%% to canary", observation.TrafficPercent)
	if share := health.ObservedTrafficPercent; share != nil {
		_, _ = fmt.Fprintf(w, " · observed %.1f%% of sampled requests", *share)
	}
	_, _ = fmt.Fprintln(w)
	if health.SampleStatus == "insufficient" {
		_, _ = fmt.Fprintln(w, "  Insufficient request samples")
	}
	printComparisonCanarySample(w, "Canary", health.CandidateDeploymentID, observation.Candidate)
	printComparisonCanarySample(w, "Predecessor", health.PredecessorDeploymentID, observation.Stable)
}

func printComparisonCanarySample(w io.Writer, name, deployment string, sample *api.RolloutDecisionSample) {
	if sample == nil {
		return
	}
	_, _ = fmt.Fprintf(w, "  %s %s · %d requests · %d 5xx", name, deployment, sample.Requests, sample.ServerErrors)
	if sample.Requests > 0 {
		_, _ = fmt.Fprintf(w, " (%.1f%%)", 100*float64(sample.ServerErrors)/float64(sample.Requests))
	}
	if sample.P95LatencyMS > 0 {
		_, _ = fmt.Fprintf(w, " · p95 %.1f ms", sample.P95LatencyMS)
	}
	if sample.ProbeRequests > 0 {
		_, _ = fmt.Fprintf(w, " · synthetic probes %d/%d 5xx", sample.ProbeServerErrors, sample.ProbeRequests)
	}
	_, _ = fmt.Fprintln(w)
}
