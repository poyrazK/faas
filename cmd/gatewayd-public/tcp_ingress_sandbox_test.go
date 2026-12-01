package main

import (
	"context"
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/state"
)

type scriptedSource struct {
	results []error
}

func (s *scriptedSource) ListEnabledTCPListeners(context.Context) ([]state.TCPListener, error) {
	err := s.results[0]
	s.results = s.results[1:]
	if err != nil {
		return nil, err
	}
	return []state.TCPListener{{ID: "sandbox:x:1"}}, nil
}

// The sandbox supervisor starts while its store cannot be read: a failed
// read counts as no ports until one succeeds, and is returned after that so
// tcpd keeps the ports it has bound.
func TestStartupTolerantSource(t *testing.T) {
	down := errors.New("postgres down")
	var reported []error
	src := &startupTolerantSource{source: &scriptedSource{results: []error{down, nil, down}}, onError: func(err error) { reported = append(reported, err) }}
	if rows, err := src.ListEnabledTCPListeners(context.Background()); err != nil || len(rows) != 0 {
		t.Fatalf("before a read: %v %v", rows, err)
	}
	if len(reported) != 1 || !errors.Is(reported[0], down) {
		t.Fatalf("reported %v", reported)
	}
	if rows, err := src.ListEnabledTCPListeners(context.Background()); err != nil || len(rows) != 1 {
		t.Fatalf("first read: %v %v", rows, err)
	}
	if _, err := src.ListEnabledTCPListeners(context.Background()); !errors.Is(err, down) {
		t.Fatalf("after a read: %v", err)
	}
}
