package main

import (
	"errors"
	"flag"
	"time"

	"github.com/onebox-faas/faas/pkg/flags"
)

// rolloutOptions are `gregale flag rollout set`'s staged-rollout options.
type rolloutOptions struct {
	stages       string
	every        time.Duration
	metric       string
	maxDecrease  float64
	minUnits     int
	minRequests  int64
	maxErrorRate string
	maxP95       time.Duration
}

var rolloutPlanFlags = []string{"every", "metric", "max-decrease", "min-units", "min-requests", "max-error-rate", "max-p95"}

// flagsRolloutEdit is a plain percentage, a staged plan (--stages) or the
// removal of one (--stages none).
func flagsRolloutEdit(key string, bp int, fs *flag.FlagSet, o rolloutOptions) (flagsEdit, error) {
	if o.stages == "" {
		if flagSetAny(fs, rolloutPlanFlags...) {
			return nil, errors.New("--every, --metric and the threshold options need --stages")
		}
		return flagsPercent(key, bp), nil
	}
	if o.stages == "none" {
		if flagSetAny(fs, rolloutPlanFlags...) {
			return nil, errors.New("--stages none takes no other rollout option")
		}
		clear := flags.EditClearProgression(key)
		percent := flags.EditPercent(key, bp)
		return func(cfg *flags.Config) (string, error) {
			if _, err := clear(cfg); err != nil {
				return "", err
			}
			return percent(cfg)
		}, nil
	}
	stages, err := flags.ParseStages(o.stages)
	if err != nil {
		return nil, err
	}
	plan := flags.RolloutPlan{Stages: stages, Every: o.every, MinRequests: o.minRequests, MaxP95LatencyMS: int(o.maxP95 / time.Millisecond)}
	if o.every < 0 || o.maxP95 < 0 || o.minRequests < 0 {
		return nil, errors.New("--every, --max-p95 and --min-requests must be positive")
	}
	if o.maxErrorRate != "" {
		rate, err := flags.ParsePercent(o.maxErrorRate)
		if err != nil {
			return nil, err
		}
		plan.SetMaxHTTP5xxBP(rate)
	}
	if o.metric != "" {
		plan.Metric = &flags.RolloutMetric{Event: o.metric, MaxDecrease: o.maxDecrease / 100, MinUnits: o.minUnits}
	} else if flagSetAny(fs, "max-decrease", "min-units") {
		return nil, errors.New("--max-decrease and --min-units need --metric")
	}
	return flagsEdit(flags.EditProgression(key, bp, plan)), nil
}
