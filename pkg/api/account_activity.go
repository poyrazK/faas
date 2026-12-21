package api

import "time"

// InsightAccountActivityEvent is an event recorded for a customer account.
type InsightAccountActivityEvent struct {
	ID         string            `json:"id"`
	Event      string            `json:"event"`
	At         time.Time         `json:"at"`
	Properties map[string]string `json:"properties"`
}

// InsightAccountActivityPage contains events in reverse chronological order.
type InsightAccountActivityPage struct {
	From       time.Time                     `json:"from"`
	Until      time.Time                     `json:"until"`
	Events     []InsightAccountActivityEvent `json:"events"`
	NextCursor string                        `json:"next_cursor,omitempty"`
}
