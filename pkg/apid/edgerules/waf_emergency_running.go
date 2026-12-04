package edgerules

import (
	"context"
	"encoding/json"
	"log/slog"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// gatewayReceiptDaemon is the daemon name gatewayd-internal reports
// runtime config apply receipts under (ADR-1700).
const gatewayReceiptDaemon = "gatewayd-internal"

// WAFEmergencyRevisionStore reads gateway receipts and stored versions of
// edge_waf_emergency_rules.
type WAFEmergencyRevisionStore interface {
	ListRuntimeConfigApplyReceipts(ctx context.Context, keys []string) ([]state.RuntimeConfigApplyReceipt, error)
	GetRuntimeConfigRevision(ctx context.Context, key string, scope state.RuntimeConfigScope, scopeID string, version int64) (state.RuntimeConfigRevision, error)
}

// StoredWAFEmergencyRuleSet parses the stored edge_waf_emergency_rules
// value; an empty value or one that does not parse reads as no rules.
func StoredWAFEmergencyRuleSet(raw json.RawMessage) api.EdgeWAFEmergencyRuleSet {
	if len(raw) == 0 {
		return api.EdgeWAFEmergencyRuleSet{}
	}
	set, err := api.ParseEdgeWAFEmergencyRuleSet(raw)
	if err != nil {
		return api.EdgeWAFEmergencyRuleSet{}
	}
	return set
}

// GatewayWAFEmergencyRuleSet is the WAF emergency rule set the gateways run
// (ADR-20261202210153): the newest version of edge_waf_emergency_rules a
// gatewayd-internal runs, by its receipts (RunningGatewayVersion). apid
// checks a value's frame but cannot compile its SecLang, and a gateway keeps
// its previous set when a value does not compile, so the stored value alone
// could show customers a rule nothing runs. Without gateway receipts (no
// gateway reports them, or they cannot be read) it is stored, the set at
// storedVersion.
func GatewayWAFEmergencyRuleSet(ctx context.Context, store WAFEmergencyRevisionStore, stored api.EdgeWAFEmergencyRuleSet, storedVersion int64, log *slog.Logger) api.EdgeWAFEmergencyRuleSet {
	if store == nil {
		return stored
	}
	if log == nil {
		log = slog.Default()
	}
	receipts, err := store.ListRuntimeConfigApplyReceipts(ctx, []string{api.EdgeWAFEmergencyRulesKey})
	if err != nil {
		log.Warn("waf emergency rules: read gateway receipts", "err", err)
		return stored
	}
	running, ok := RunningGatewayVersion(receipts)
	switch {
	case !ok:
		return stored
	case running <= 0:
		// No gateway runs a stored version: they run the default, no rules.
		return api.EdgeWAFEmergencyRuleSet{}
	case running == storedVersion:
		return stored
	}
	rev, err := store.GetRuntimeConfigRevision(ctx, api.EdgeWAFEmergencyRulesKey, state.RuntimeConfigScopeGlobal, "", running)
	if err != nil {
		log.Warn("waf emergency rules: read applied version", "version", running, "err", err)
		return stored
	}
	return StoredWAFEmergencyRuleSet(rev.NewValue)
}

// RunningGatewayVersion is the newest version a gatewayd-internal runs,
// from its global-scope receipts. A gateway keeps one receipt per key: an
// applied receipt names the version it runs; a failed one names it in its
// error (api.EdgeWAFEmergencyReceiptRunning: the previous set, an earlier
// version a restarted gateway fell back to, or v0 for none). A failed
// receipt from a gateway too old to name it reads as the version before.
// ok is false without gateway receipts.
func RunningGatewayVersion(receipts []state.RuntimeConfigApplyReceipt) (int64, bool) {
	reported, running := false, int64(-1)
	for _, rc := range receipts {
		if rc.Daemon != gatewayReceiptDaemon || rc.Scope != state.RuntimeConfigScopeGlobal {
			continue
		}
		reported = true
		v := rc.Version
		if rc.Status != state.RuntimeConfigReceiptApplied {
			if named, ok := api.EdgeWAFEmergencyReceiptRunning(rc.Error); ok {
				v = named
			} else {
				v = rc.Version - 1
			}
		}
		running = max(running, v)
	}
	return running, reported
}
