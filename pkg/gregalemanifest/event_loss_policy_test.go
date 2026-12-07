package gregalemanifest

import (
	"strings"
	"testing"
)

func TestManifestEventLossPolicy(t *testing.T) {
	for _, tc := range []struct {
		name string
		doc  string
		want string
		toml bool
	}{
		{name: "yaml", doc: "event_triggers: []\nevent_loss_policy: {lookback: 15m, max_event_loss: 0, limit: 50}"},
		{name: "toml", doc: "[triggers]\nevent = []\n[event_loss_policy]\nlookback = '15m'\nmax_event_loss = 0\nlimit = 50", toml: true},
		{name: "missing subscriptions", doc: "event_loss_policy: {lookback: 15m}", want: "explicit event subscription declaration"},
		{name: "invalid lookback", doc: "event_triggers: []\nevent_loss_policy: {lookback: 0s}", want: "positive duration"},
		{name: "negative budget", doc: "event_triggers: []\nevent_loss_policy: {lookback: 15m, max_event_loss: -1}", want: "must be non-negative"},
		{name: "oversized limit", doc: "event_triggers: []\nevent_loss_policy: {lookback: 15m, limit: 101}", want: "limit must be between"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parse := ParseBytes
			if tc.toml {
				parse = ParseTOMLBytes
			}
			m, err := parse([]byte(tc.doc))
			if err == nil {
				err = m.Validate()
			}
			if tc.want != "" {
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("validation = %v, want %q", err, tc.want)
				}
				return
			}
			if err != nil || m.EventLossPolicy == nil || m.EventLossPolicy.Lookback != "15m" ||
				m.EventLossPolicy.MaxEventLoss != 0 || m.EventLossPolicy.Limit != 50 {
				t.Fatalf("manifest = %+v, %v", m, err)
			}
		})
	}
}

func TestManifestCumulativeEventLossPolicy(t *testing.T) {
	for _, tc := range []struct {
		config, wantError string
	}{
		{"{mode: cumulative, min_events: 3, limit: 2}", ""},
		{"{mode: cumulative, min_events: 3, hold_timeout: 10m}", ""},
		{"{mode: cumulative, min_events: 3, hold_timeout: 0s}", "hold_timeout must be a positive duration"},
		{"{lookback: 15m, hold_timeout: 10m}", "hold_timeout requires cumulative mode"},
		{"{mode: cumulative}", "positive min_events"},
		{"{mode: cumulative, min_events: 3, lookback: 15m}", "omitted lookback"},
		{"{min_events: 3, lookback: 15m}", "requires cumulative mode"},
		{"{mode: unknown, lookback: 15m}", "mode must be"},
	} {
		m, err := ParseBytes([]byte("event_triggers: []\nevent_loss_policy: " + tc.config))
		if err == nil {
			err = m.Validate()
		}
		if tc.wantError == "" {
			if err != nil || m.EventLossPolicy.MinEvents != 3 {
				t.Fatalf("%s: got %v, %v", tc.config, m, err)
			}
		} else if err == nil || !strings.Contains(err.Error(), tc.wantError) {
			t.Fatalf("%s: got %v, want %q", tc.config, err, tc.wantError)
		}
	}
	m, err := ParseTOMLBytes([]byte("[triggers]\nevent = []\n[event_loss_policy]\nmode = 'cumulative'\nmin_events = 3\nhold_timeout = '10m'"))
	if err != nil || m.Validate() != nil || m.EventLossPolicy.MinEvents != 3 || m.EventLossPolicy.HoldTimeout != "10m" {
		t.Fatalf("cumulative TOML = %v, %v", m, err)
	}
}

func TestManifestReleaseEventLossWatch(t *testing.T) {
	for _, tc := range []struct {
		format, input, errorPart string
	}{
		{"yaml", "event_triggers: []\nevent_loss_watch:\n  min_events: 2\n  max_event_loss: 0\n", ""},
		{"yaml", "event_triggers: []\nevent_loss_watch:\n  min_events: 2\n  on_breach: rollback\n", ""},
		{"yaml", "event_triggers: []\nevent_loss_watch: {min_events: 2, on_breach: rollback, window_seconds: 5}", "at least 30"},
		{"yaml", "event_triggers: []\nevent_loss_watch:\n  min_events: 2\n  on_breach: revert\n", "on_breach"},
		{"toml", "[triggers]\nevent = []\n[event_loss_watch]\nmin_events = 2\non_breach = 'rollback'\n", ""},
		{"yaml", "event_loss_watch:\n  min_events: 2\n", "explicit event subscription"},
		{"yaml", "event_triggers: []\nevent_loss_watch:\n  min_events: 0\n", "min_events"},
		{"yaml", "event_triggers: []\nevent_loss_watch:\n  min_events: 2\n  max_event_loss: -1\n", "max_event_loss"},
		{"toml", "[triggers]\nevent = []\n[event_loss_watch]\nmin_events = 2\nwindow_seconds = 1801\n", "window_seconds"},
		{"toml", "[triggers]\nevent = []\n[event_loss_watch]\nmin_events = 2\nwindow_seconds = 1800\n", ""},
	} {
		t.Run(tc.format+"/"+tc.errorPart, func(t *testing.T) {
			var m *Manifest
			var err error
			if tc.format == "toml" {
				m, err = ParseTOMLBytes([]byte(tc.input))
			} else {
				m, err = ParseBytes([]byte(tc.input))
			}
			if err == nil {
				err = m.Validate()
			}
			if tc.errorPart != "" {
				if err == nil || !strings.Contains(err.Error(), tc.errorPart) {
					t.Fatalf("validation = %v, want %q", err, tc.errorPart)
				}
			} else if err != nil || m.EventLossWatch == nil || m.EventLossWatch.MinEvents != 2 {
				t.Fatalf("parsed manifest = %+v, validation = %v", m, err)
			}
		})
	}
}

func TestManifestReleaseEventExecutionWatch(t *testing.T) {
	for _, tc := range []struct {
		name, doc, wantError string
	}{
		{"yaml", "event_triggers: []\nevent_execution_watch: {window_seconds: 600, min_events: 2, max_failed_events: 1}", ""},
		{"toml", "[triggers]\nevent = []\n[event_execution_watch]\nwindow_seconds = 600\nmin_events = 2\nmax_failed_events = 1", ""},
		{"missing-declaration", "event_execution_watch: {min_events: 2}", "explicit event subscription"},
		{"empty-sample", "event_triggers: []\nevent_execution_watch: {min_events: 0}", "min_events"},
		{"oversized-sample", "event_triggers: []\nevent_execution_watch: {min_events: 1001}", "min_events"},
		{"oversized-window", "event_triggers: []\nevent_execution_watch: {min_events: 2, window_seconds: 1801}", "window_seconds"},
		{"negative-budget", "event_triggers: []\nevent_execution_watch: {min_events: 2, max_failed_events: -1}", "max_failed_events"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parse := ParseBytes
			if tc.name == "toml" {
				parse = ParseTOMLBytes
			}
			m, err := parse([]byte(tc.doc))
			if err == nil {
				err = m.Validate()
			}
			if tc.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantError) {
					t.Fatalf("validation = %v, want %q", err, tc.wantError)
				}
				return
			}
			if err != nil || m.EventExecutionWatch == nil || m.EventExecutionWatch.MinEvents != 2 ||
				m.EventExecutionWatch.MaxFailedEvents != 1 || m.EventExecutionWatch.WindowSeconds != 600 {
				t.Fatalf("execution watch = %+v, validation = %v", m, err)
			}
		})
	}
}

func TestManifestReleaseEventExecutionRollback(t *testing.T) {
	for _, tc := range []struct {
		name, doc, wantError string
	}{
		{"yaml", "event_triggers: []\nevent_execution_watch: {min_events: 2, on_breach: rollback, max_terminal_failed_events: 0}", ""},
		{"toml", "[triggers]\nevent = []\n[event_execution_watch]\nmin_events = 2\non_breach = 'rollback'\nmax_terminal_failed_events = 0", ""},
		{"short-window", "event_triggers: []\nevent_execution_watch: {min_events: 2, on_breach: rollback, window_seconds: 5, max_terminal_failed_events: 0}", "at least 30"},
		{"minimum-window", "event_triggers: []\nevent_execution_watch: {min_events: 2, on_breach: rollback, window_seconds: 30, max_terminal_failed_events: 0}", ""},
		{"invalid-action", "event_triggers: []\nevent_execution_watch: {min_events: 2, on_breach: retry}", "on_breach"},
		{"absent-budget", "event_triggers: []\nevent_execution_watch: {min_events: 2, on_breach: rollback}", "requires max_terminal_failed_events"},
		{"negative-budget", "event_triggers: []\nevent_execution_watch: {min_events: 2, on_breach: rollback, max_terminal_failed_events: -1}", "non-negative"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parse := ParseBytes
			if tc.name == "toml" {
				parse = ParseTOMLBytes
			}
			m, err := parse([]byte(tc.doc))
			if err == nil {
				err = m.Validate()
			}
			if tc.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantError) {
					t.Fatalf("validation = %v, want %q", err, tc.wantError)
				}
				return
			}
			if err != nil || m.EventExecutionWatch == nil || m.EventExecutionWatch.OnBreach != "rollback" ||
				m.EventExecutionWatch.MaxTerminalFailedEvents == nil || *m.EventExecutionWatch.MaxTerminalFailedEvents != 0 {
				t.Fatalf("rollback watch = %+v, validation = %v", m, err)
			}
		})
	}
}
