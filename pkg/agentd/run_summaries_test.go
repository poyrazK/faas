package agentd_test

// adr: 20270101112000

import (
	"context"
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/agentd"
)

type summaryStore struct {
	due, expired     int64
	writes, prunings int
	err              error
}

func (s *summaryStore) SummariseRuns(context.Context) (int64, error) {
	s.writes++
	n := min(s.due, 2)
	s.due -= n
	return n, s.err
}

func (s *summaryStore) PruneRunSummaries(context.Context) (int64, error) {
	s.prunings++
	n := min(s.expired, 2)
	s.expired -= n
	return n, nil
}

func TestSummariseOnce(t *testing.T) {
	ctx := context.Background()
	on := &summaryStore{due: 3, expired: 1}
	if err := agentd.New(nil, nil, agentd.Config{}, nil).WithRunSummaries(on, true).SummariseOnce(ctx); err != nil || on.due != 0 || on.expired != 0 || on.writes != 3 || on.prunings != 2 {
		t.Fatalf("on: %+v, %v", on, err)
	}
	// Off, expired summaries still go.
	off := &summaryStore{due: 3, expired: 1}
	if err := agentd.New(nil, nil, agentd.Config{}, nil).WithRunSummaries(off, false).SummariseOnce(ctx); err != nil || off.writes != 0 || off.expired != 0 {
		t.Fatalf("off: %+v, %v", off, err)
	}
	down := &summaryStore{err: errors.New("down")}
	if err := agentd.New(nil, nil, agentd.Config{}, nil).WithRunSummaries(down, true).SummariseOnce(ctx); err == nil {
		t.Fatal("a failed write is not reported")
	}
}
