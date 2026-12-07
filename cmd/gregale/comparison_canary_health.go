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
		fmt.Fprintf(w, "Canary hold %s\n", strings.ReplaceAll(strings.TrimPrefix(rule, "hold_"), "_", " "))
	}
	observation := health.Observation
	if observation == nil {
		fmt.Fprintf(w, "Canary health evidence %s · no recorded observation\n", health.Status)
		return
	}
	fmt.Fprintf(w, "Canary health evidence %s · step %d · %s to %s\n", health.Status, observation.Step+1, observation.WindowStart, observation.WindowEnd)
	if observation.Rule != health.HoldRule {
		fmt.Fprintf(w, "  Recorded decision %s\n", strings.ReplaceAll(observation.Rule, "_", " "))
	}
	fmt.Fprintf(w, "  Traffic configured %d%% to canary", observation.TrafficPercent)
	if share := health.ObservedTrafficPercent; share != nil {
		fmt.Fprintf(w, " · observed %.1f%% of sampled requests", *share)
	}
	fmt.Fprintln(w)
	if health.SampleStatus == "insufficient" {
		fmt.Fprintln(w, "  Insufficient request samples")
	}
	printComparisonCanarySample(w, "Canary", health.CandidateDeploymentID, observation.Candidate)
	printComparisonCanarySample(w, "Predecessor", health.PredecessorDeploymentID, observation.Stable)
}

func printComparisonCanarySample(w io.Writer, name, deployment string, sample *api.RolloutDecisionSample) {
	if sample == nil {
		return
	}
	fmt.Fprintf(w, "  %s %s · %d requests · %d 5xx", name, deployment, sample.Requests, sample.ServerErrors)
	if sample.Requests > 0 {
		fmt.Fprintf(w, " (%.1f%%)", 100*float64(sample.ServerErrors)/float64(sample.Requests))
	}
	if sample.P95LatencyMS > 0 {
		fmt.Fprintf(w, " · p95 %.1f ms", sample.P95LatencyMS)
	}
	if sample.ProbeRequests > 0 {
		fmt.Fprintf(w, " · synthetic probes %d/%d 5xx", sample.ProbeServerErrors, sample.ProbeRequests)
	}
	fmt.Fprintln(w)
}
