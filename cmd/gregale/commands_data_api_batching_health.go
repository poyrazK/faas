// adr: 20261220183129 — readiness reports whether requests are batched.
package main

import (
	"encoding/json"
	"fmt"
)

// dataAPIHealthBatching is the runtime's engine batching report. Counts are
// since the runtime started; a runtime that predates the report sends none.
type dataAPIHealthBatching struct {
	State               string  `json:"state"`
	Reason              string  `json:"reason,omitempty"`
	Transactions        *uint64 `json:"transactions,omitempty"`
	BackgroundEnds      *uint64 `json:"background_ends,omitempty"`
	BackgroundEndErrors *uint64 `json:"background_end_errors,omitempty"`
	PassedThrough       *uint64 `json:"passed_through,omitempty"`
}

func parseDataAPIHealthBatching(raw json.RawMessage) *dataAPIHealthBatching {
	if len(raw) == 0 {
		return nil
	}
	invalid := &dataAPIHealthBatching{State: "invalid"}
	var report dataAPIHealthBatching
	if json.Unmarshal(raw, &report) != nil {
		return invalid
	}
	counts := []*uint64{report.Transactions, report.BackgroundEnds, report.BackgroundEndErrors, report.PassedThrough}
	switch report.State {
	case "on":
		for _, count := range counts {
			// Match the runtime's Number.isSafeInteger JSON representation contract.
			if count == nil || *count > (1<<53)-1 {
				return invalid
			}
		}
		if report.Reason != "" || *report.BackgroundEndErrors > *report.BackgroundEnds {
			return invalid
		}
	case "off", "direct":
		for _, count := range counts {
			if count != nil {
				return invalid
			}
		}
		if (report.State == "off") != (report.Reason == "") || (report.State == "direct" && report.Reason != "unsupported_connection") {
			return invalid
		}
	default:
		return invalid
	}
	return &report
}

func writeDataAPIBatching(app string, report *dataAPIHealthBatching) error {
	if report == nil {
		return nil
	}
	var err error
	switch report.State {
	case "on":
		_, err = fmt.Fprintf(osStdout, "Engine batching: on; %d transactions batched; %d read commits sent without waiting, %d refused by the database; %d statements passed through\n",
			*report.Transactions, *report.BackgroundEnds, *report.BackgroundEndErrors, *report.PassedThrough)
	case "off":
		_, err = fmt.Fprintf(osStdout, "Engine batching: off; turn it on with gregale data-api configure %s --engine-batching on\n", app)
	case "direct":
		_, err = fmt.Fprintln(osStdout, "Engine batching: on, but not used: the database connection is not one the runtime can batch (it needs sslmode=verify-full or a local database)")
	default:
		_, err = fmt.Fprintf(osStdout, "Engine batching: %s\n", report.State)
	}
	return err
}
