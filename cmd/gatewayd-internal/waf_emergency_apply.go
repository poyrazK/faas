package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/edgewaf"
	"github.com/onebox-faas/faas/pkg/state"
)

// errWAFInlineDisabled is the failed apply a gateway reports while
// FAAS_EDGE_WAF_INLINE_DISABLED=1 keeps emergency checks off, so apid and
// operators do not read the set as running on it (ADR-20261202210153).
var errWAFInlineDisabled = errors.New("in-path WAF checks are disabled on this gateway (FAAS_EDGE_WAF_INLINE_DISABLED=1)")

// wafEmergencyFallbackRevisions is how many earlier versions a gateway that
// starts with an uncompilable value tries before running no rules.
const wafEmergencyFallbackRevisions = 20

// wafEmergencyRevisionReader lists the stored versions of a runtime key.
type wafEmergencyRevisionReader interface {
	ListRuntimeConfigRevisions(ctx context.Context, key string, scope state.RuntimeConfigScope, scopeID string, limit int) ([]state.RuntimeConfigRevision, error)
}

// wafEmergencyApplier applies edge_waf_emergency_rules versions to rules.
type wafEmergencyApplier struct {
	rules     *edgewaf.EmergencyRules
	revisions wafEmergencyRevisionReader // nil: no fallback
	disabled  bool                       // FAAS_EDGE_WAF_INLINE_DISABLED=1
	log       *slog.Logger
}

// apply compiles version and makes it the set checks run. A version that
// does not compile leaves the previous set running; a gateway that has none
// yet (it just started) falls back to the newest earlier version that
// compiles, so a bad stored value never leaves a restarted node without
// rules. The error, which becomes the failed receipt, names the version the
// gateway runs instead, for apid's customer view (ADR-20261202210153
// decision 4).
func (a wafEmergencyApplier) apply(ctx context.Context, value json.RawMessage, version int64) error {
	if a.disabled {
		return errors.New(api.EdgeWAFEmergencyReceiptError(0, errWAFInlineDisabled))
	}
	err := a.rules.SetVersion(value, version)
	if err == nil {
		return nil
	}
	if _, loaded := a.rules.Running(); !loaded {
		a.fallback(ctx, version)
	}
	running, _ := a.rules.Running()
	return errors.New(api.EdgeWAFEmergencyReceiptError(running, err))
}

// fallback loads the newest version below failed that compiles.
func (a wafEmergencyApplier) fallback(ctx context.Context, failed int64) {
	if a.revisions == nil {
		return
	}
	revs, err := a.revisions.ListRuntimeConfigRevisions(ctx, api.EdgeWAFEmergencyRulesKey, state.RuntimeConfigScopeGlobal, "", wafEmergencyFallbackRevisions)
	if err != nil {
		a.log.Warn("edge waf emergency rules: list earlier versions", "err", err)
		return
	}
	for _, rev := range revs {
		if rev.Version >= failed || len(rev.NewValue) == 0 || string(rev.NewValue) == "null" {
			continue
		}
		if err := a.rules.SetVersion(rev.NewValue, rev.Version); err == nil {
			a.log.Warn("edge waf emergency rules: stored version does not compile; running an earlier one", "failed", failed, "running", rev.Version)
			return
		}
	}
}
