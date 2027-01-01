// adr: 20261222121500
package main

import (
	"errors"
	"flag"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// agentSearchUsage lists the flags that find runs and traces by what happened
// in them (amendment 9).
const agentSearchUsage = "[--tool NAME] [--model NAME] [--min-cost USD] [--min-duration TIME] [--since TIME] [--until TIME] [--looped] [--text TEXT] [--score-below N] [--score NAME]"

// addAgentSearchFlags adds them to a list command. --looped=false keeps those
// without a loop.
func addAgentSearchFlags(fs *flag.FlagSet, q *api.AgentSearch) {
	fs.StringVar(&q.Tool, "tool", "", "only those that called this tool")
	fs.StringVar(&q.Model, "model", "", "only those that called this model")
	fs.Func("min-cost", "only those whose model calls cost at least this many US dollars", func(raw string) (err error) {
		q.MinCostMillicents, err = parseUSDMillicents(raw)
		return err
	})
	fs.DurationVar(&q.MinDuration, "min-duration", 0, "only those that took at least this long")
	now := time.Now()
	fs.Func("since", "only from this time on", func(raw string) (err error) {
		q.Since, err = agentSearchTime(raw, now)
		return err
	})
	fs.Func("until", "only before this time", func(raw string) (err error) {
		q.Until, err = agentSearchTime(raw, now)
		return err
	})
	fs.BoolFunc("looped", "only those that kept repeating the same tool calls", func(raw string) error {
		looped, err := strconv.ParseBool(raw)
		if err != nil {
			return errors.New("give true or false")
		}
		q.Looped = &looped
		return nil
	})
	fs.StringVar(&q.Text, "text", "", "only those with this text in what was recorded")
	fs.StringVar(&q.Score, "score", "", "the name of the score --score-below looks at")
	fs.Func("score-below", "only those with a score under this", func(raw string) error {
		v, err := strconv.ParseFloat(raw, 64)
		if err != nil || !(v >= 0 && v <= 1) {
			return errors.New("give a number from 0 to 1")
		}
		q.ScoreBelow = &v
		return nil
	})
}

// agentSearchTime reads a day, an RFC3339 time, or how long ago, such as 2h
// or 7d.
func agentSearchTime(raw string, now time.Time) (time.Time, error) {
	if days, ok := strings.CutSuffix(raw, "d"); ok {
		if n, err := strconv.Atoi(days); err == nil && n > 0 && n <= 3650 {
			return now.AddDate(0, 0, -n).UTC(), nil
		}
	}
	if ago, err := time.ParseDuration(raw); err == nil && ago > 0 {
		return now.Add(-ago).UTC(), nil
	}
	for _, layout := range []string{time.RFC3339, time.DateOnly} {
		if at, err := time.Parse(layout, raw); err == nil {
			return at.UTC(), nil
		}
	}
	return time.Time{}, errors.New("give a time such as 2h, 7d, 2026-12-31 or 2026-12-31T08:00:00Z")
}
