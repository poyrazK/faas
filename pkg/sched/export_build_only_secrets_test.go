package sched

import (
	"sort"

	"github.com/onebox-faas/faas/pkg/state"
)

// SealedEnvKeysFromRows exposes the wake path's secret selection as the
// environment keys it delivers.
func SealedEnvKeysFromRows(rows []state.AppSecret, accountID, appID, scope string, grants map[string]string) ([]string, error) {
	delivery, err := sealedEnvDeliveryFromRows(rows, accountID, appID, scope, grants)
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(delivery.Entries))
	for _, entry := range delivery.Entries {
		keys = append(keys, entry.Key)
	}
	sort.Strings(keys)
	return keys, nil
}
