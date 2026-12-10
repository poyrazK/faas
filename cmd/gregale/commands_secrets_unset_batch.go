package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

type secretBatchRemoval struct {
	Key               string `json:"key"`
	RevocationID      string `json:"revocation_id"`
	Status            string `json:"revocation_status"`
	TargetCount       int    `json:"target_count"`
	AcknowledgedCount int    `json:"acknowledged_count"`
	PendingCount      int    `json:"pending_count"`
}

type secretsUnsetBatchReceipt struct {
	App                 string               `json:"app"`
	Scope               string               `json:"scope"`
	Status              string               `json:"status"`
	RequestedKeys       []string             `json:"requested_keys"`
	RemovedKeys         []string             `json:"removed_keys"`
	Removals            []secretBatchRemoval `json:"removals"`
	NotSetKeys          []string             `json:"not_set_keys,omitempty"`
	UnattemptedKeys     []string             `json:"unattempted_keys,omitempty"`
	UnconfirmedKey      string               `json:"unconfirmed_key,omitempty"`
	RestartRequested    bool                 `json:"restart_requested"`
	WakeID              string               `json:"wake_id,omitempty"`
	WaitForAckRequested bool                 `json:"wait_for_ack_requested"`
	Warnings            []string             `json:"warnings,omitempty"`
}

// secretNotSet reports the API's answer for a key that is not set.
func secretNotSet(err error) bool {
	var ae *api.APIError
	return errors.As(err, &ae) && ae.Problem.Code == api.CodeSecretNotFound
}

func batchRemoval(key string, row api.AppSecretRevocationResponse) secretBatchRemoval {
	return secretBatchRemoval{key, row.ID, row.Status, row.TargetCount, row.AcknowledgedCount, row.PendingCount}
}

func executeSecretsUnsetBatch(client *Client, app string, keys []string, scope string, restart, wait bool, timeout time.Duration) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	receipt := secretsUnsetBatchReceipt{App: app, Scope: scopeOrDefault(scope), Status: "removing", RequestedKeys: keys, RemovedKeys: []string{}, Removals: []secretBatchRemoval{}, WaitForAckRequested: wait}
	fail := func(title string, err error) int {
		if errors.Is(ctx.Err(), context.Canceled) {
			err = fmt.Errorf("%w: %w", err, context.Canceled)
		}
		receipt.Status = "incomplete"
		if jsonOutput {
			if code := jsonOut(writeJSON(receipt)); code != 0 {
				return code
			}
		}
		if len(receipt.RemovedKeys) == 0 {
			return printErr(title, err)
		}
		return printConfigurationPartialError(title, err, app, scope, "Secret removal saved for the confirmed keys; remaining steps are unconfirmed.", receipt.RemovedKeys, receipt.WakeID)
	}
	for i, key := range keys {
		readCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		row, err := unsetSecretWithStatus(readCtx, client, app, key, scope)
		cancel()
		if err != nil && secretNotSet(err) && len(keys) > 1 {
			// Prod hunt r101: a key that was never set stopped the batch
			// and left every later key set. Removing it is already done.
			receipt.NotSetKeys = append(receipt.NotSetKeys, key)
			if !jsonOutput {
				PrintWarn(osStdout, "%s was not set (scope=%s); nothing to remove", key, scopeOrDefault(scope))
			}
			continue
		}
		if err != nil {
			receipt.UnconfirmedKey = key
			receipt.UnattemptedKeys = append([]string(nil), keys[i+1:]...)
			if len(receipt.UnattemptedKeys) > 0 {
				err = fmt.Errorf("%w; not attempted: %s", err, strings.Join(receipt.UnattemptedKeys, ", "))
			}
			return fail("Removal of "+key+" was not confirmed", err)
		}
		receipt.RemovedKeys = append(receipt.RemovedKeys, key)
		receipt.Removals = append(receipt.Removals, batchRemoval(key, row))
		if !jsonOutput {
			PrintOK(osStdout, "%s unset (scope=%s, revocation=%s)", key, scopeOrDefault(scope), row.ID)
		}
	}
	if len(receipt.RemovedKeys) == 0 {
		// Nothing changed, so nothing restarts or waits; both output modes
		// fail the same way.
		receipt.Status = "not_set"
		if jsonOutput {
			if code := jsonOut(writeJSON(receipt)); code != 0 {
				return code
			}
			return 1
		}
		return printErr("No secrets removed", fmt.Errorf("none of %s is set on %s (scope=%s)", strings.Join(keys, ", "), app, scopeOrDefault(scope)))
	}
	if wait {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	if restart {
		restartCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		wakeID, parked, err := restartAfterSecretChange(restartCtx, client, app, scope)
		cancel()
		if err != nil {
			return fail("Secrets removed, but restart was not confirmed", err)
		}
		if parked {
			restart = false
			receipt.Warnings = append(receipt.Warnings, parkedSecretChangeNote)
			if !jsonOutput {
				PrintOK(osStdout, "%s", parkedSecretChangeNote)
			}
		} else {
			receipt.RestartRequested, receipt.WakeID = true, wakeID
			if wakeID == "" {
				return fail("Restart identifier missing", errors.New("restart was accepted without a wake identifier; inspect current operations before retrying"))
			}
		}
	}
	if wait {
		for i, row := range receipt.Removals {
			if row.RevocationID == "" {
				return fail("Removal acknowledgement unavailable", fmt.Errorf("%s has no revocation identifier", row.Key))
			}
			progress, err := waitForSecretRevocationAck(ctx, client, app, row.RevocationID)
			if progress.ID != "" {
				receipt.Removals[i] = batchRemoval(row.Key, progress)
			}
			if err != nil {
				return fail("Removal acknowledgement incomplete for "+row.Key, err)
			}
			if !jsonOutput {
				PrintOK(osStdout, "%s: all %d authorized runtime(s) acknowledged removal", row.Key, progress.AcknowledgedCount)
			}
		}
	}
	receipt.Status = "deleted"
	if jsonOutput {
		return jsonOut(writeJSON(receipt))
	}
	if restart {
		PrintOK(osStdout, "One restart requested after all removals (wake_id=%s)", receipt.WakeID)
	} else if len(receipt.Warnings) == 0 {
		PrintWarn(osStdout, "Running instances may retain removed secrets until reload or their next cold wake.")
	}
	printSecretUpdateNextSteps(app, scope, receipt.WakeID, receipt.RemovedKeys...)
	return 0
}
