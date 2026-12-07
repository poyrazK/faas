package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/edgewaf"
	"github.com/onebox-faas/faas/pkg/state"
)

// errWAFInlineDisabled is the failed apply a gateway reports while
// FAAS_EDGE_WAF_INLINE_DISABLED=1 keeps emergency checks off, so apid and
// operators do not read the set as running on it (ADR-20261202210153).
var errWAFInlineDisabled = errors.New("in-path WAF checks are disabled on this gateway (FAAS_EDGE_WAF_INLINE_DISABLED=1)")

// wafEmergencyFallbackRevisions bounds the revision listing a fallback
// reads to find the version before the failed one.
const wafEmergencyFallbackRevisions = 5

// wafEmergencyRevisionReader lists the stored versions of a runtime key.
type wafEmergencyRevisionReader interface {
	ListRuntimeConfigRevisions(ctx context.Context, key string, scope state.RuntimeConfigScope, scopeID string, limit int) ([]state.RuntimeConfigRevision, error)
}

// wafEmergencyApplier applies edge_waf_emergency_rules versions to rules.
// The runtime config watcher retries a failed version every interval until
// it is replaced, so the applier remembers the last failed version and
// answers again without recompiling it or retrying the fallback, once a
// set runs.
type wafEmergencyApplier struct {
	rules     *edgewaf.EmergencyRules
	revisions wafEmergencyRevisionReader // nil: no fallback
	disabled  bool                       // FAAS_EDGE_WAF_INLINE_DISABLED=1
	log       *slog.Logger

	mu            sync.Mutex
	failedVersion int64 // last version that failed; 0: none
	failedErr     error
}

// apply compiles version and makes it the set checks run. A version that
// does not compile leaves the previous set running; a gateway that has none
// yet (it just started) falls back to the version before, if that
// compiles, so a bad stored value does not leave a restarted node without
// the rules the fleet ran last. The error, which becomes the failed receipt, names the version the
// gateway runs instead, for apid's customer view (ADR-20261202210153
// decision 4).
func (a *wafEmergencyApplier) apply(ctx context.Context, value json.RawMessage, version int64) error {
	if a.disabled {
		return errors.New(api.EdgeWAFEmergencyReceiptError(0, errWAFInlineDisabled))
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if version > 0 && version == a.failedVersion {
		return a.failedErr
	}
	err := a.rules.SetVersion(value, version)
	if err == nil {
		a.failedVersion, a.failedErr = 0, nil
		return nil
	}
	settled := true
	if _, loaded := a.rules.Running(); !loaded {
		settled = a.fallback(ctx, version)
	}
	running, _ := a.rules.Running()
	failedErr := errors.New(api.EdgeWAFEmergencyReceiptError(running, err))
	// Remember the failure once it is settled: a set runs, or the fallback
	// read the revisions and none could run. A fallback that could not
	// list revisions tries again on the next retry.
	if settled {
		a.failedVersion, a.failedErr = version, failedErr
	}
	return failedErr
}

// fallback loads the version just below failed, if it compiles. A null
// value is a set with no rules (ParseEdgeWAFEmergencyRuleSet), which an
// operator may have stored to clear the rules, so it counts.
// It reports whether it settled: false only when the revisions could not
// be read.
func (a *wafEmergencyApplier) fallback(ctx context.Context, failed int64) bool {
	if a.revisions == nil {
		return true
	}
	revs, err := a.revisions.ListRuntimeConfigRevisions(ctx, api.EdgeWAFEmergencyRulesKey, state.RuntimeConfigScopeGlobal, "", wafEmergencyFallbackRevisions)
	if err != nil {
		a.log.Warn("edge waf emergency rules: list earlier versions", "err", err)
		return false
	}
	for _, rev := range revs {
		if rev.Version >= failed {
			continue
		}
		// Only the version just before: the set the fleet ran last. An
		// older one may hold a rule an operator replaced on purpose (a
		// false-positive block), so it is never revived; if this one does
		// not compile either, the gateway runs no rules.
		value := rev.NewValue
		if len(value) == 0 {
			value = json.RawMessage("null") // the key was reset: no rules
		}
		if err := a.rules.SetVersion(value, rev.Version); err != nil {
			a.log.Error("edge waf emergency rules: neither the stored version nor the one before compiles; running no emergency rules",
				"failed", failed, "previous", rev.Version, "err", err)
			return true
		}
		a.log.Error("edge waf emergency rules: stored version does not compile; running the version before it",
			"failed", failed, "running", rev.Version)
		return true
	}
	return true
}
